import * as NodeCrypto from "node:crypto";
import { sendNotification } from "web-push";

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

function observation(row) {
  const pending = row.pendingRuntimeRequest;
  const child = row.lineage?.relationshipToParent === "subagent" || row.lineage?.workflowStep;
  let kind;
  let id = row.latestRunId;
  if (pending) {
    kind = pending.kind === "user_input" ? "input" : "approval";
    id = pending.id;
  } else if (!child && !row.delegatedFrom && !row.latestRunStopRequested && !row.latestRunQuiet) {
    if (row.status === "failed") kind = "failed";
    if (
      row.status === "completed" &&
      !row.activeRunId &&
      !row.activityRunStatus &&
      !row.runningSubagentCount &&
      !(row.pendingBackgroundTasks ?? []).some(
        (t) => !t.taskId?.startsWith("pull-request-watch:"),
      ) &&
      !(Date.parse(row.snoozedUntil) > Date.now())
    )
      kind = "completed";
  }
  // Keep only delivery metadata. Never retain prompts, diffs, errors or thread titles.
  return {
    id: row.id,
    projectId: row.projectId,
    tags: row.tags ?? [],
    kind,
    parent:
      row.delegatedFrom?.threadId ??
      (child || row.lineage?.sideChat ? row.lineage.parentThreadId : null),
    key: kind && id ? JSON.stringify([row.id, pending ? "request" : kind, id]) : null,
  };
}

export function createDelivery(
  { config, subscriptions, save },
  send = sendNotification,
  grace = 2000,
) {
  const sessions = new Map();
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
  const rows = new Map();
  const recent = new Map();
  const timers = new Map();
  let hideTags = false;
  let hidden = [];
  let access = false;
  let settings = false;
  let snapshot = false;
  const ready = () => access && settings && snapshot;
  const valid = (sessionId) => access && sessions.get(sessionId) > Date.now();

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
  function permitted(row, device) {
    if (device.onlyNeeded && row.kind === "completed") return false;
    if (device.projects && !device.projects.includes(row.projectId)) return false;
    if (!hideTags || !hidden.length) return true;
    const seen = new Set();
    let thread = row;
    while (thread?.parent && !seen.has(thread.id)) {
      seen.add(thread.id);
      thread = rows.get(thread.parent);
    }
    return !!thread && !seen.has(thread.id) && !hidden.some((tag) => thread.tags.includes(tag));
  }
  function disconnect() {
    for (const timer of timers.values()) clearTimeout(timer);
    timers.clear();
    sessions.clear();
    rows.clear();
    snapshot = settings = access = false;
  }
  async function dispatch(sessionId, device, row, attempt = 0) {
    if (!device || !ready() || !valid(sessionId) || subscriptions.get(sessionId) !== device)
      return null;
    if (row && (rows.get(row.id)?.key !== row.key || !permitted(rows.get(row.id), device)))
      return null;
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
  function update(thread, initial) {
    const row = observation(thread);
    const previous = rows.get(row.id);
    rows.set(row.id, row);
    if (initial || previous?.key === row.key) return;
    if (previous?.key) {
      clearTimeout(timers.get(previous.key));
      timers.delete(previous.key);
    }
    if (!row.key) return;
    // Let an active page acknowledge this exact transition before contacting Apple.
    const delay = thread.latestRunBackgroundWake && row.kind === "completed" ? grace + 5000 : grace;
    const recipients = [...subscriptions.keys()];
    timers.set(
      row.key,
      setTimeout(() => {
        timers.delete(row.key);
        for (const id of recipients) {
          const device = subscriptions.get(id);
          const key = id + ":" + row.key;
          if (!device || recent.get(key) > Date.now() || !ready() || !permitted(row, device))
            continue;
          remember(key);
          void dispatch(id, device, row);
        }
      }, delay),
    );
  }
  function ingest(stream, item) {
    if (stream === "subscribeAuthAccess") {
      const add = (session) => {
        const scopes = session.permissions ?? session.scopes;
        if (session.method === "browser-session-cookie" && scopes.includes("orchestration:read")) {
          sessions.set(session.sessionId, Date.parse(session.expiresAt));
        } else sessions.delete(session.sessionId);
      };
      if (item.type === "snapshot") {
        sessions.clear();
        for (const session of item.payload.clientSessions) add(session);
        access = true;
      }
      if (item.type === "clientUpserted") add(item.payload);
      if (item.type === "clientRemoved") sessions.delete(item.payload.sessionId);
      if (access) {
        for (const id of subscriptions.keys()) if (!valid(id)) forget(id, "access-revoked");
        for (const id of outcomes.keys()) if (!valid(id)) outcomes.delete(id);
      }
    } else if (stream === "subscribeServerConfig") {
      const patch = item.type === "settingsPatched";
      const value =
        item.type === "snapshot"
          ? item.config.settings
          : item.type === "settingsUpdated"
            ? item.payload.settings
            : patch
              ? item.payload.set
              : null;
      if (!value) return;
      const reset = item.payload?.reset ?? [];
      if (!patch || reset.includes("hideTaggedThreads")) hideTags = false;
      if (!patch || reset.includes("hiddenThreadTags")) hidden = [];
      hideTags = value.hideTaggedThreads ?? hideTags;
      if (value.hiddenThreadTags)
        hidden = value.hiddenThreadTags.map((tag) => tag.trim()).filter(Boolean);
      settings = true;
    } else if (stream === "orchestration.subscribeShell") {
      if (item.kind === "snapshot") {
        // Project enrichment snapshots intentionally have no thread rows.
        if (item.resolvedRepositoryIdentityRoots !== undefined) return;
        rows.clear();
        for (const thread of item.snapshot.threads) update(thread, true);
        snapshot = true;
      } else if (item.kind === "thread.updated") {
        if (item.location === "active" && !item.thread.deletedAt && !item.thread.archivedAt)
          update(item.thread, false);
        else rows.delete(item.thread.id);
      } else if (item.kind === "thread.removed") rows.delete(item.threadId);
      else if (item.kind === "thread.patched" || item.kind === "snapshot-required")
        throw new Error("Resync required");
    }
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
