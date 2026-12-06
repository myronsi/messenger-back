// Validates the contract: package version == info.version, every WebSocket
// example matches its schema, and every event has an example.
import { readFileSync, readdirSync, existsSync } from "node:fs";
import { join } from "node:path";
import Ajv2020 from "ajv/dist/2020.js";
import addFormats from "ajv-formats";
import { apiDir, bundle, loadEvents, readJson, readSpec } from "./lib.mjs";
import { compileWsTypes, lostFields } from "./ws-types.mjs";

const errors = [];
const spec = readSpec();
const pkg = readJson(join(apiDir, "package.json"));

if (pkg.version !== spec.info.version) {
  errors.push(`api/package.json version ${pkg.version} differs from openapi.yaml info.version ${spec.info.version}`);
}

const HTTP_METHODS = ["get", "put", "post", "delete", "patch", "head", "options", "trace"];
for (const [path, item] of Object.entries(spec.paths ?? {})) {
  for (const method of HTTP_METHODS) {
    const op = item?.[method];
    if (!op?.tags?.includes("calls") || op.operationId === "getCallConfig") continue;
    if (!op.responses?.["503"]) errors.push(`${method.toUpperCase()} ${path} (${op.operationId}) is tagged calls but declares no 503 response`);
  }
}

const events = loadEvents();
const defs = bundle(spec, events);
const ajv = new Ajv2020({ strict: false, allErrors: true });
addFormats(ajv);

let validated = 0;
for (const dir of ["client", "server"]) {
  const examplesDir = join(apiDir, "websocket", "examples", dir);
  for (const name of Object.keys(events[dir])) {
    const file = join(examplesDir, `${name}.json`);
    if (!existsSync(file)) {
      errors.push(`missing example websocket/examples/${dir}/${name}.json`);
      continue;
    }
    const validate = ajv.compile({ $defs: defs, $ref: `#/$defs/${events[dir][name].title}` });
    if (!validate(JSON.parse(readFileSync(file, "utf8")))) {
      errors.push(`websocket/examples/${dir}/${name}.json: ${ajv.errorsText(validate.errors)}`);
    }
    validated++;
  }
  for (const f of existsSync(examplesDir) ? readdirSync(examplesDir) : []) {
    if (!(f.replace(".json", "") in events[dir])) errors.push(`example without schema: websocket/examples/${dir}/${f}`);
  }
}

// Negative checks: the schemas must actually reject bad payloads.
const negative = [
  ["ClientMessageEvent", { type: "message", chat_id: "42", data: { type: "text", content: "x" } }],
  ["ServerMessageEvent", { type: "message", event_id: 1, chat_id: "42", data: {} }],
  ["ClientMessageEvent", { type: "message", client_temp_id: "c-1", chat_id: "42", data: { type: "file", content: "x" } }],
  ["ClientMessageEvent", { type: "message", client_temp_id: "c-1", chat_id: "42", data: { type: "file", attachment_id: null } }],
  ["ServerHelloEvent", { type: "hello", event_id: "1", chat_id: "42", data: { api_version: "2.0.0", min_client_api_version: "2.0.0", user_id: "1" } }],
];
const sendMessage = (body) => ({ client_temp_id: "c-1", ...body });
const ATTACHMENT = "5f0c8a64-2f2b-4c7e-9d0e-6b1f3a2c4d5e";
const ALBUM = [ATTACHMENT, "5f0c8a64-2f2b-4c7e-9d0e-6b1f3a2c4d5f"];
const STROKE = { type: "stroke", color: "#ff0000", width: 0.01, points: [0.1, 0.2, 0.3, 0.4] };
const POLL = { question: "Where do we meet?", options: ["Café", "Park"] };
const PLACE = { latitude: 52.520008, longitude: 13.404954, accuracy_m: 20, title: "Alexanderplatz" };
const LABEL = { type: "text", color: "#0000ff", x: 0.5, y: 0.5, size: 0.05, text: "here" };
const drawn = (...items) => [{ attachment_id: ATTACHMENT, drawing: { version: 1, items } }];
negative.push(
  ["ServerAckEvent", { type: "ack", event_id: "1", chat_id: "42", client_temp_id: "c-1", data: { message_id: "7" } }],
  ["ServerAckEvent", { type: "ack", event_id: "1", chat_id: "42", client_temp_id: "c-1", data: { message_id: "7", created_at: null } }],
  ["ServerAckEvent", { type: "ack", event_id: "1", chat_id: "42", client_temp_id: "c-1", data: { message_id: null, created_at: null } }],
  ["SendMessageRequest", sendMessage({ type: "text" })],
  ["SendMessageRequest", sendMessage({ type: "text", content: null })],
  ["SendMessageRequest", sendMessage({ type: "text", content: "" })],
  ["SendMessageRequest", sendMessage({ type: "text", content: "x", attachment_id: "5" })],
  ["SendMessageRequest", sendMessage({ type: "file" })],
  ["SendMessageRequest", sendMessage({ type: "file", attachment_id: null })],
  ["SendMessageRequest", sendMessage({ type: "file", attachment_id: "5" })],
  ["SendMessageRequest", sendMessage({ type: "file", attachment_ids: [ATTACHMENT] })],
  ["SendMessageRequest", sendMessage({ type: "file", attachment_ids: [ATTACHMENT, ATTACHMENT] })],
  ["SendMessageRequest", sendMessage({ type: "file", attachment_id: ATTACHMENT, attachment_ids: ALBUM })],
  ["SendMessageRequest", sendMessage({ type: "voice", attachment_ids: ALBUM })],
  ["SendMessageRequest", sendMessage({ type: "text", content: "x", drawings: drawn(STROKE) })],
  ["SendMessageRequest", sendMessage({ type: "sticker" })],
  ["SendMessageRequest", sendMessage({ type: "sticker", sticker_id: "9", content: "x" })],
  ["SendMessageRequest", sendMessage({ type: "sticker", sticker_id: "9", attachment_id: ATTACHMENT })],
  ["SendMessageRequest", sendMessage({ type: "text", content: "x", sticker_id: "9" })],
  ["SendMessageRequest", sendMessage({ type: "file", attachment_id: ATTACHMENT, sticker_id: "9" })],
  ["SendMessageRequest", sendMessage({ type: "file", attachment_id: ATTACHMENT, drawings: drawn() })],
  ["SendMessageRequest", sendMessage({ type: "file", attachment_id: ATTACHMENT, drawings: drawn({ ...STROKE, text: "x" }) })],
  ["SendMessageRequest", sendMessage({ type: "file", attachment_id: ATTACHMENT, drawings: drawn({ ...LABEL, points: [0, 0] }) })],
  ["SendMessageRequest", sendMessage({ type: "file", attachment_id: ATTACHMENT, drawings: drawn({ ...STROKE, color: "red" }) })],
  ["SendMessageRequest", sendMessage({ type: "file", attachment_id: ATTACHMENT, drawings: drawn({ ...STROKE, points: [0, 2] }) })],
  ["SendMessageRequest", sendMessage({ type: "poll" })],
  ["SendMessageRequest", sendMessage({ type: "poll", poll: POLL, content: "x" })],
  ["SendMessageRequest", sendMessage({ type: "poll", poll: { ...POLL, options: ["Only"] } })],
  ["SendMessageRequest", sendMessage({ type: "poll", poll: { ...POLL, quiz: { explanation: "x" } } })],
  ["SendMessageRequest", sendMessage({ type: "text", content: "x", poll: POLL })],
  ["SendMessageRequest", sendMessage({ type: "contact" })],
  ["SendMessageRequest", sendMessage({ type: "contact", contact: { user_id: "7" }, sticker_id: "9" })],
  ["SendMessageRequest", sendMessage({ type: "location", location: { latitude: 91, longitude: 0 } })],
  ["SendMessageRequest", sendMessage({ type: "location", location: PLACE, attachment_id: ATTACHMENT })],
  ["SendMessageRequest", sendMessage({ type: "sticker", sticker_id: "9", location: PLACE })],
  ["PollVoteRequest", { options: [0, 0] }],
  ["CreateStickerPackRequest", { title: "" }],
  ["CreateStickerPackRequest", { title: "Cats", owner_id: "1" }],
  ["AddStickerRequest", { attachment_id: ATTACHMENT }],
  ["AddStickerRequest", { attachment_id: "5", emoji: "🐱" }],
  ["ReportStickerPackRequest", { reason: "boring" }],
  ["StickerPackSlug", "short"],
  ["StickerPackSlug", "has-a-dash-in"],
);
// Compatible MINOR releases add fields to server events; clients must be able to ignore them.
const positive = [
  ["ServerAckEvent", { type: "ack", event_id: "1", chat_id: "42", client_temp_id: "c-1", data: {} }],
  ["SendMessageRequest", sendMessage({ type: "text", content: "x" })],
  ["SendMessageRequest", sendMessage({ type: "file", attachment_id: ATTACHMENT })],
  ["SendMessageRequest", sendMessage({ type: "file", attachment_ids: ALBUM, content: "Trip" })],
  ["SendMessageRequest", sendMessage({ type: "file", attachment_id: ATTACHMENT, reply_to: "7", drawings: drawn(STROKE, LABEL) })],
  ["SendMessageRequest", sendMessage({ type: "voice", attachment_id: ATTACHMENT, content: null })],
  ["SendMessageRequest", sendMessage({ type: "sticker", sticker_id: "9", reply_to: "7" })],
  ["SendMessageRequest", sendMessage({ type: "poll", poll: POLL, reply_to: "7" })],
  ["SendMessageRequest", sendMessage({ type: "poll", poll: { ...POLL, anonymous: false, quiz: { correct_option: 1, explanation: "Easy" } } })],
  ["SendMessageRequest", sendMessage({ type: "contact", contact: { user_id: "7" } })],
  ["SendMessageRequest", sendMessage({ type: "location", location: PLACE })],
  ["PollVoteRequest", { options: [] }],
  ["PollVoteRequest", { options: [0, 2] }],
  ["CreateStickerPackRequest", { title: "Cats" }],
  ["AddStickerRequest", { attachment_id: ATTACHMENT, emoji: "🐱" }],
  ["ReorderStickersRequest", { sticker_ids: ["9", "8"] }],
  ["ReportStickerPackRequest", { reason: "spam" }],
  ["StickerPackSlug", "AB3XK9QWERTY"],
  ["ServerHelloEvent", { type: "hello", event_id: "1", chat_id: null, new_envelope_field: 1, data: { api_version: "2.1.0", min_client_api_version: "2.0.0", user_id: "1", new_field: true } }],
];
for (const [title, payload] of positive) {
  const validateOk = ajv.compile({ $defs: defs, $ref: `#/$defs/${title}` });
  if (!validateOk(payload)) errors.push(`${title} rejected a valid payload: ${ajv.errorsText(validateOk.errors)}`);
}
for (const [title, payload] of negative) {
  if (ajv.compile({ $defs: defs, $ref: `#/$defs/${title}` })(payload)) errors.push(`${title} accepted an invalid payload`);
}

for (const field of lostFields(bundle(spec, events), await compileWsTypes(bundle(spec, events), ""))) {
  errors.push(`dist/ws-events.d.ts lost the field ${field} of its JSON Schema`);
}

if (errors.length) {
  console.error(errors.map((e) => `✗ ${e}`).join("\n"));
  process.exit(1);
}
console.log(`✓ version ${spec.info.version}; ${validated} WebSocket examples valid`);
