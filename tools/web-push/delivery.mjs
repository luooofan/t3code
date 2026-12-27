import * as NodeCrypto from "node:crypto";
import { sendNotification } from "web-push";
import { createT3Events } from "./t3-events.mjs";

// A provider response can contain endpoint details. Only admit known diagnostic codes.
function failureReason(status, body) {
  if (!status) return "send-failed";
  if (status === 400 && typeof body === "string") {
    if (body.trim() === "BadWebPushTopic") return "BadWebPushTopic";
    try {
      if (JSON.parse(body)?.reason === "BadWebPushTopic") return "BadWebPushTopic";
    } catch {
      // Non-JSON rejection. Do not forward the body or parser error.
    }
  }
  return "provider-rejected";
}

// Same native replacement tag as apps/web/src/threadNotifications.ts.
export function threadTag(environmentId, threadId) {
  const key = environmentId + ":" + threadId;
  let hash = 0xcbf29ce484222325n;
  for (let i = 0; i < key.length; i++) {
    hash = BigInt.asUintN(64, (hash ^ BigInt(key.charCodeAt(i))) * 0x100000001b3n);
  }
  return hash.toString(16).padStart(16, "0");
}

export function createDelivery(
  { config, subscriptions, save },
  send = sendNotification,
  grace = 2000,
) {
  // One redacted outcome per paired browser, in memory only. Never log device or session IDs.
  const outcomes = new Map();
  function report(sessionId, outcome) {
    outcomes.set(sessionId, outcome);
    console.info(
      "Web Push",
      new Date().toISOString(),
      outcome.id?.slice(0, 8) ?? "-",
      outcome.kind,
      outcome.status ?? "-",
      outcome.removed ?? outcome.reason ?? "-",
    );
  }
  const recent = new Map();
  const timers = new Map();
  const events = createT3Events({
    onTransition: schedule,
    onAccessChange(valid) {
      for (const id of subscriptions.keys()) if (!valid(id)) forget(id, "access-revoked");
      for (const id of outcomes.keys()) if (!valid(id)) outcomes.delete(id);
    },
  });
  const { ready, valid, ingest } = events;

  const forget = (sessionId, reason = "manual", outcome) => {
    if (subscriptions.delete(sessionId)) {
      save();
      report(sessionId, { ...(outcome ?? { kind: "remove", at: Date.now() }), removed: reason });
    }
    if (reason === "access-revoked") outcomes.delete(sessionId);
  };
  function remember(key) {
    recent.set(key, Date.now() + 10 * 60_000);
    while (recent.size > 4096 || recent.values().next().value < Date.now())
      recent.delete(recent.keys().next().value);
  }
  function disconnect() {
    for (const timer of timers.values()) clearTimeout(timer);
    timers.clear();
    events.reset();
  }
  async function dispatch(sessionId, device, row, attempt = 0) {
    if (!device || !ready() || !valid(sessionId) || subscriptions.get(sessionId) !== device)
      return null;
    if (row && !events.isCurrent(row, device)) return null;
    const id = NodeCrypto.randomUUID();
    // Tests must not silently replace a preceding test. Real threads keep their stable tag.
    const tag = row ? threadTag(config.environmentId, row.id) : "test-" + id.slice(0, 8);
    // Apple rejects the 13-character test tag as a non-canonical Base64URL HTTP Topic.
    const topic = row ? tag : id.replaceAll("-", "").slice(0, 16);
    const data = {
      id,
      tag,
      kind: row?.kind ?? "test",
      locale: device.locale,
      silent: !device.sound,
      environmentId: config.environmentId,
      threadId: row?.id,
    };
    const trace = { id: data.id, kind: row ? "event" : "test", at: Date.now() };
    const current = () =>
      subscriptions.get(sessionId) === device && !(outcomes.get(sessionId)?.at > trace.at);
    try {
      const result = await send(device.subscription, JSON.stringify(data), {
        TTL: row ? 300 : 60,
        urgency: "high",
        topic,
        timeout: 8000,
        vapidDetails: config.vapid,
      });
      const outcome = { ...trace, status: result?.statusCode };
      if (current()) report(sessionId, outcome);
      return { accepted: true, outcome };
    } catch (error) {
      if (subscriptions.get(sessionId) !== device) return null;
      const status = Number.isInteger(error.statusCode) ? error.statusCode : 0;
      if (status === 404 || status === 410) {
        if (current()) forget(sessionId, "endpoint-expired", { ...trace, status });
        return null;
      }
      const outcome = { ...trace, status, reason: failureReason(status, error.body) };
      const latest = current();
      if (latest) report(sessionId, outcome);
      if (latest && row && attempt < 2 && (!status || status === 429 || status >= 500)) {
        const retryAfter = Number(error.headers?.["retry-after"]) || 0;
        const delay = Math.max(5 * (attempt + 1), retryAfter);
        if (delay <= 90) {
          const key = sessionId + ":" + row.key;
          timers.set(
            key,
            setTimeout(() => {
              timers.delete(key);
              void dispatch(sessionId, device, row, attempt + 1);
            }, delay * 1000),
          );
        }
      }
      return { accepted: false, outcome };
    }
  }
  function schedule(row, previous) {
    if (previous?.key) {
      clearTimeout(timers.get(previous.key));
      timers.delete(previous.key);
    }
    if (!row.key) return;
    // Let an active page acknowledge this exact transition before contacting Apple.
    const delay = row.backgroundWake && row.kind === "completed" ? grace + 5000 : grace;
    const recipients = [...subscriptions.keys()];
    timers.set(
      row.key,
      setTimeout(() => {
        timers.delete(row.key);
        for (const id of recipients) {
          const device = subscriptions.get(id);
          const key = id + ":" + row.key;
          if (!device || recent.get(key) > Date.now() || !ready() || !events.permitted(row, device))
            continue;
          remember(key);
          void dispatch(id, device, row);
        }
      }, delay),
    );
  }
  const testResult = (id) => dispatch(id, subscriptions.get(id), null);
  return {
    disconnect,
    ingest,
    ready,
    valid,
    forget,
    outcome: (id) => outcomes.get(id),
    testResult,
    test: async (id) => (await testResult(id))?.accepted === true,
    // A focused page owns its in-app alert. Background and suspended pages use push.
    route(id, key, focused) {
      if (!ready() || !valid(id) || !subscriptions.has(id)) return true;
      const token = id + ":" + key;
      if (recent.get(token) > Date.now()) return false;
      if (!focused) return false;
      remember(token);
      return true;
    },
  };
}
