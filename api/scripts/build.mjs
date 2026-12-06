// Generates dist/: the OpenAPI document, the bundled WebSocket schemas and docs, REST and WebSocket types and the version constant.
import { copyFileSync, mkdirSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import openapiTS, { astToString } from "openapi-typescript";
import { pathToFileURL } from "node:url";
import { apiDir, bundle, loadEvents, loadWsDocs, readSpec } from "./lib.mjs";
import { compileWsTypes } from "./ws-types.mjs";

const dist = join(apiDir, "dist");
rmSync(dist, { recursive: true, force: true });
mkdirSync(dist, { recursive: true });

const spec = readSpec();
const version = spec.info.version;
const banner = `/* Generated from api/openapi.yaml ${version}. Do not edit. */\n`;

copyFileSync(join(apiDir, "openapi.yaml"), join(dist, "openapi.yaml"));

const ast = await openapiTS(pathToFileURL(join(apiDir, "openapi.yaml")));
writeFileSync(join(dist, "schema.d.ts"), banner + astToString(ast));

const defs = bundle(spec, loadEvents());
writeFileSync(join(dist, "ws-events.schema.json"), JSON.stringify({ $schema: "https://json-schema.org/draft/2020-12/schema", $defs: defs }, null, 2) + "\n");
writeFileSync(join(dist, "ws-docs.json"), JSON.stringify(loadWsDocs(apiDir), null, 2) + "\n");
writeFileSync(join(dist, "ws-events.d.ts"), await compileWsTypes(defs, banner));

writeFileSync(join(dist, "index.js"), `export const API_VERSION = ${JSON.stringify(version)};\n`);
writeFileSync(
  join(dist, "index.d.ts"),
  `${banner}export declare const API_VERSION: ${JSON.stringify(version)};\n` +
    `export type { paths, components, operations } from "./schema.js";\n` +
    `export * from "./ws-events.js";\n`,
);
console.log(`✓ dist/ built for ${version}`);
