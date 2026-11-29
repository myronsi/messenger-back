// Channel post delivery: load_00000 posts to a channel at RATE posts per second, and every other virtual user
// holds a socket as an online subscriber and measures the time from post to delivery. The seed adds silent
// subscribers that never connect, so a channel of 10,000 with 1,000 sockets is 10 % online.
//
//   go run ./loadtest/seed -users 1000 -channel 10000 -out loadtest/users.json
//   k6 run -e VUS=1000 -e RATE=1 -e DURATION=120 loadtest/channel.js
//
// One user may send 30 messages per 10 s (bursts of 20), so RATE stays at 2 or below. The sockets open over RAMP
// seconds: a thousand at once overflow the accept queue of a local Docker port and are refused.
import ws from "k6/ws";
import { check, sleep } from "k6";
import { Counter, Trend } from "k6/metrics";
import { socketURL, users } from "./lib.js";

const VUS = Number(__ENV.VUS || users.length);
const RATE = Number(__ENV.RATE || 1);
const DURATION = Number(__ENV.DURATION || 120);
const RAMP = Number(__ENV.RAMP || 20);
const WARMUP = Number(__ENV.WARMUP || RAMP + 10);
const delivery = new Trend("channel_delivery_ms", true);
const acks = new Trend("channel_ack_ms", true);
const errors = new Counter("channel_errors");
const delivered = new Counter("channel_posts_delivered");
const posted = new Counter("channel_posts_sent");
const closedEarly = new Counter("ws_closed_early");
const RUN = __ENV.RUN_ID || String(Date.now());
const listeners = VUS - 1;
const expected = Math.floor(RATE * DURATION) * listeners;

export const options = {
  scenarios: {
    channel: { executor: "per-vu-iterations", vus: VUS, iterations: 1, maxDuration: `${WARMUP + DURATION + 90}s` },
  },
  thresholds: {
    channel_delivery_ms: ["p(99)<1000"],
    channel_ack_ms: ["p(99)<500"],
    channel_errors: ["count==0"],
    ws_ticket_failures: ["count==0"],
    ws_closed_early: ["count==0"],
    channel_posts_delivered: [`count>=${Math.floor(expected * 0.9)}`],
  },
};

const startedAt = Date.now();

export default function () {
  const u = users[__VU - 1];
  const poster = __VU === 1;
  sleep(((__VU - 1) * RAMP) / VUS);
  const sentAt = {};
  let n = 0;
  const url = socketURL(u);
  if (!url) return;
  const opened = Date.now();
  const lifetime = (WARMUP + DURATION + 5) * 1000 - (opened - startedAt);
  const res = ws.connect(url, {}, (socket) => {
    socket.on("close", () => {
      if (Date.now() - opened < lifetime) closedEarly.add(1);
    });
    socket.on("message", (raw) => {
      const ev = JSON.parse(raw);
      if (ev.type === "ack" && sentAt[ev.client_temp_id]) {
        acks.add(Date.now() - sentAt[ev.client_temp_id]);
      } else if (ev.type === "error") {
        errors.add(1);
      } else if (!poster && ev.type === "message") {
        const m = ev.data.message;
        if (m.content && m.content.startsWith("t=")) {
          delivery.add(Date.now() - Number(m.content.slice(2)));
          delivered.add(1);
        }
      }
    });
    if (poster) {
      socket.setTimeout(() => {
        const start = Date.now();
        socket.setInterval(() => {
          if (Date.now() - start >= DURATION * 1000) return;
          const temp = `${RUN}-post-${n++}`;
          sentAt[temp] = Date.now();
          posted.add(1);
          socket.send(JSON.stringify({ type: "message", client_temp_id: temp, chat_id: u.chat_id, data: { type: "text", content: `t=${Date.now()}` } }));
        }, 1000 / RATE);
      }, WARMUP * 1000);
    }
    socket.setTimeout(() => socket.close(), lifetime);
  });
  check(res, { "upgraded (101)": (r) => r && r.status === 101 });
}
