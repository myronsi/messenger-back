import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { compile } from "json-schema-to-typescript";
import ts from "typescript";

const SCHEMA_MAPS = new Set(["properties", "patternProperties", "$defs", "definitions", "dependentSchemas"]);
const DATA = new Set(["const", "enum", "default", "examples", "example"]);

const isObject = (value) => !!value && typeof value === "object" && !Array.isArray(value);
const isNever = (schema) => isObject(schema) && isObject(schema.not) && Object.keys(schema.not).length === 0;
const mapValues = (map, fn) => Object.fromEntries(Object.entries(map).map(([key, value]) => [key, fn(value)]));

function mergeBranch(parent, branch) {
  const base = {
    type: parent.type ?? "object",
    properties: structuredClone(parent.properties),
    required: parent.required ?? [],
    ...(parent.additionalProperties !== undefined && { additionalProperties: parent.additionalProperties }),
  };
  if (!isObject(branch) || branch.$ref) return { allOf: [base, branch] };
  const properties = structuredClone({ ...parent.properties, ...branch.properties });
  const required = [...new Set([...base.required, ...(branch.required ?? [])])].filter((name) => properties[name]?.tsType !== "never");
  return { ...base, ...branch, properties, required };
}

export function forTypes(node) {
  if (Array.isArray(node)) return node.map(forTypes);
  if (!isObject(node)) return node;
  if (isNever(node)) return node.description ? { tsType: "never", description: node.description } : { tsType: "never" };
  const out = {};
  for (const [key, value] of Object.entries(node)) {
    if (DATA.has(key)) out[key] = value;
    else if (SCHEMA_MAPS.has(key) && isObject(value)) out[key] = mapValues(value, forTypes);
    else out[key] = forTypes(value);
  }
  const union = out.oneOf ? "oneOf" : out.anyOf ? "anyOf" : null;
  if (!union || !isObject(out.properties)) return out;
  return {
    ...(out.title && { title: out.title }),
    ...(out.description && { description: out.description }),
    [union]: out[union].map((branch) => mergeBranch(out, branch)),
  };
}

export const compileWsTypes = (defs, bannerComment) =>
  compile(
    forTypes({
      title: "WebSocketEvent",
      description: "Any WebSocket event, in either direction.",
      oneOf: [{ $ref: "#/$defs/ClientEvent" }, { $ref: "#/$defs/ServerEvent" }],
      $defs: defs,
    }),
    "WebSocketEvent",
    { bannerComment, additionalProperties: false, declareExternallyReferenced: true, strictIndexSignatures: true },
  );

export function lostFields(defs, dts) {
  const dir = mkdtempSync(join(tmpdir(), "ws-types-"));
  try {
    const file = join(dir, "ws-events.d.ts");
    writeFileSync(file, dts);
    const program = ts.createProgram([file], { strict: true, noEmit: true, target: ts.ScriptTarget.ES2022, types: [] });
    const checker = program.getTypeChecker();
    const source = program.getSourceFile(file);
    const exported = new Map(checker.getExportsOfModule(checker.getSymbolAtLocation(source)).map((symbol) => [symbol.name, symbol]));
    const parts = (type) =>
      (type.isUnion() ? type.types : [type]).filter((part) => !(part.flags & (ts.TypeFlags.Null | ts.TypeFlags.Undefined)));
    const typeOf = (symbol) => checker.getTypeOfSymbolAtLocation(symbol, source);
    const lost = [];

    const walk = (schema, types, path) => {
      if (!isObject(schema) || schema.$ref || isNever(schema) || !types.length) return;
      for (const [name, child] of Object.entries(isObject(schema.properties) ? schema.properties : {})) {
        if (isNever(child)) continue;
        const found = types.map((type) => checker.getPropertyOfType(type, name));
        if (found.some((symbol) => !symbol)) lost.push(`${path}.${name}`);
        walk(child, found.filter(Boolean).flatMap((symbol) => parts(typeOf(symbol))), `${path}.${name}`);
      }
      for (const union of ["oneOf", "anyOf"]) {
        (schema[union] ?? []).forEach((branch, index) => {
          if (!isObject(branch) || branch.$ref || !isObject(branch.properties)) return;
          const names = Object.keys(branch.properties).filter((name) => !isNever(branch.properties[name]));
          const matching = types.filter((type) => names.every((name) => checker.getPropertyOfType(type, name)));
          if (!matching.length) lost.push(`${path}.${union}[${index}] (${names.join(", ")})`);
          else walk(branch, matching, `${path}.${union}[${index}]`);
        });
      }
      if (isObject(schema.items)) {
        const elements = types.flatMap((type) => {
          const element = checker.getIndexTypeOfType(type, ts.IndexKind.Number);
          return element ? parts(element) : [];
        });
        walk(schema.items, elements, `${path}[]`);
      }
    };

    for (const ref of [...defs.ClientEvent.oneOf, ...defs.ServerEvent.oneOf]) {
      const name = ref.$ref.split("/").pop();
      const symbol = exported.get(name);
      if (!symbol) lost.push(`${name} (no exported type)`);
      else walk(defs[name], parts(checker.getDeclaredTypeOfSymbol(symbol)), name);
    }
    return lost;
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}
