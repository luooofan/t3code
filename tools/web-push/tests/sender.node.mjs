import * as NodeTest from "node:test";
import * as NodeAssert from "node:assert/strict";
import * as NodeCrypto from "node:crypto";
import * as NodeFS from "node:fs";
import * as NodeOS from "node:os";
import * as NodePath from "node:path";
import * as NodeHttp from "node:http";
import { generateRequestDetails } from "web-push";
import { initialize, loadState } from "../storage.mjs";
import { createDelivery } from "../delivery.mjs";
import { createApi } from "../api.mjs";
import { checkReader } from "../source.mjs";

const config = {
  environmentId: "env",
  origin: "https://app.example",
  port: 12345,
  contact: "mailto:dev@example.invalid",
};
const login = {
  sessionId: "browser",
  method: "browser-session-cookie",
  permissions: ["orchestration:read"],
  expiresAt: "2099-01-01T00:00:00Z",
};
const running = {
  id: "thread",
  projectId: "one",
  title: "private",
  latestRunId: "run",
  status: "running",
};
const done = { ...running, status: "completed", latestVisibleMessage: { text: "secret" } };
const access = { type: "snapshot", payload: { clientSessions: [login] } };
const prefs = { sound: false, onlyNeeded: false, locale: "zh", projects: null };
function subscription() {
  const pair = NodeCrypto.createECDH("prime256v1");
  return {
    endpoint: "https://web.push.apple.com/device",
    keys: {
      p256dh: pair.generateKeys("base64url"),
      auth: NodeCrypto.randomBytes(16).toString("base64url"),
    },
  };
}
function harness(t, sender) {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const sent = [];
  const device = { subscription: subscription(), ...prefs };
  const subscriptions = new Map([[login.sessionId, device]]);
  const delivery = createDelivery(
    { config, subscriptions, save: () => {} },
    sender ?? (async (_sub, payload) => sent.push(JSON.parse(payload))),
  );
  const shell = (event) => delivery.ingest("orchestration.subscribeShell", event);
  const snapshot = (thread) => shell({ kind: "snapshot", snapshot: { threads: [thread] } });
  const update = (thread) => shell({ kind: "thread.updated", location: "active", thread });
  const settings = (value) =>
    delivery.ingest("subscribeServerConfig", { type: "snapshot", config: { settings: value } });
  delivery.ingest("subscribeAuthAccess", access);
  settings({});
  snapshot(running);
  return {
    sent,
    snapshot,
    update,
    settings,
    device,
    subscriptions,
    delivery,
    tick: () => t.mock.timers.tick(2200),
  };
}
NodeTest.test(
  "snapshots and repeated rows never replay, each new request and run is scoped and private",
  (t) => {
    const { snapshot, update, tick, sent } = harness(t);
    snapshot(done);
    update(done);
    tick();
    NodeAssert.equal(sent.length, 0);
    update({ ...running, pendingRuntimeRequest: { id: "q", kind: "user_input" } });
    tick();
    update({ ...running, pendingRuntimeRequest: { id: "a", kind: "command" } });
    tick();
    update({ ...running, status: "failed", lastError: "secret" });
    tick();
    update({ ...done, latestRunId: "next" });
    tick();
    NodeAssert.deepEqual(
      sent.map((p) => p.kind),
      ["input", "approval", "failed", "completed"],
    );
    NodeAssert.equal(new Set(sent.map((p) => p.tag)).size, 1);
    NodeAssert.ok(
      sent.every((p) => p.silent && p.environmentId === "env" && p.threadId === "thread"),
    );
    NodeAssert.doesNotMatch(JSON.stringify(sent), /secret|private/);
  },
);
NodeTest.test(
  "a foreground claim wins before or after the WebSocket event, a late client skips duplicate sound",
  (t) => {
    const { delivery, update, tick, sent } = harness(t);
    const route = (id, focused = true) =>
      delivery.route("browser", JSON.stringify(["thread", "completed", id]), focused);
    NodeAssert.ok(route("run"));
    update(done);
    tick();
    update({ ...done, latestRunId: "next" });
    NodeAssert.ok(route("next"));
    tick();
    NodeAssert.equal(sent.length, 0);
    NodeAssert.equal(route("bg", false), false);
    update({ ...done, latestRunId: "bg" });
    tick();
    NodeAssert.equal(route("bg"), false);
    NodeAssert.equal(sent.length, 1);
  },
);
NodeTest.test(
  "respects project scope, hidden tags, quiet runs, snooze and only when needed",
  (t) => {
    const { device, update, settings, tick, sent } = harness(t);
    settings({ hideTaggedThreads: true, hiddenThreadTags: ["private"] });
    device.projects = ["one"];
    for (const [i, change] of [
      { tags: ["private"] },
      { projectId: "two" },
      { latestRunQuiet: true },
      { latestRunStopRequested: true },
      { snoozedUntil: "2099-01-01T00:00:00Z" },
    ].entries()) {
      update({ ...done, latestRunId: String(i), ...change });
      tick();
    }
    device.onlyNeeded = true;
    update(done);
    tick();
    device.sound = true;
    update({ ...running, status: "failed" });
    tick();
    NodeAssert.deepEqual(
      sent.map((p) => [p.kind, p.silent]),
      [["failed", false]],
    );
  },
);
NodeTest.test(
  "an answered request, revoked browser or lost connection cancels pending deliveries",
  (t) => {
    const { delivery, subscriptions, update, tick, sent } = harness(t);
    update({ ...running, pendingRuntimeRequest: { id: "a", kind: "command" } });
    update(running);
    tick();
    update(done);
    delivery.ingest("subscribeAuthAccess", {
      type: "clientRemoved",
      payload: { sessionId: "browser" },
    });
    tick();
    NodeAssert.equal(subscriptions.size, 0);
    delivery.disconnect();
    NodeAssert.equal(delivery.ready(), false);
    NodeAssert.equal(sent.length, 0);
  },
);
NodeTest.test("expired endpoints are removed without retry", async (t) => {
  const { delivery, subscriptions } = harness(t, async () => {
    throw Object.assign(new Error(), { statusCode: 410 });
  });
  NodeAssert.equal(await delivery.test("browser"), false);
  NodeAssert.equal(subscriptions.size, 0);
});
NodeTest.test("transient errors retry within the budget, and stop on revoke", async (t) => {
  let count = 0;
  const { delivery, update, tick } = harness(t, async () => {
    count++;
    throw Object.assign(new Error(), { statusCode: 503 });
  });
  update(done);
  tick();
  await Promise.resolve();
  t.mock.timers.tick(5000);
  await Promise.resolve();
  NodeAssert.equal(count, 2);
  delivery.forget("browser");
  t.mock.timers.tick(11000);
  NodeAssert.equal(count, 2);
});
NodeTest.test(
  "VAPID request uses encrypted Web Push and a restart restores the protected subscription",
  (t) => {
    const dir = NodeFS.mkdtempSync(NodePath.join(NodeOS.tmpdir(), "t3-webpush-"));
    t.after(() => NodeFS.rmSync(dir, { recursive: true, force: true }));
    initialize(dir, config, "test-token");
    NodeAssert.throws(() => initialize(dir, config, "another"));
    const store = loadState(dir);
    const device = { ...prefs, subscription: subscription() };
    store.subscriptions.set("browser", device);
    store.save();
    NodeAssert.deepEqual(loadState(dir).subscriptions.get("browser"), device);
    NodeAssert.ok(
      !NodeFS.readFileSync(NodePath.join(dir, "subscriptions.bin")).includes(
        device.subscription.endpoint,
      ),
    );
    const packet = generateRequestDetails(device.subscription, "payload", {
      vapidDetails: store.config.vapid,
    });
    NodeAssert.match(packet.headers.Authorization, /^vapid /);
    NodeAssert.equal(packet.headers["Content-Encoding"], "aes128gcm");
    NodeAssert.equal(packet.body.includes("payload"), false);
  },
);
async function serve(server, t) {
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  t.after(() => server.close());
  return "http://127.0.0.1:" + server.address().port;
}
NodeTest.test(
  "the API checks cookie, origin, scope, environment, push host and unsubscribe ownership",
  async (t) => {
    const origin = config.origin;
    const server = await serve(
      NodeHttp.createServer((req, res) => {
        const authenticated = req.headers.cookie === "t3_session=ok";
        res.end(
          JSON.stringify(
            req.url.startsWith("/.well-known")
              ? { environmentId: "env", orchestrationProtocolVersion: 2 }
              : { ...login, authenticated, sessionMethod: login.method },
          ),
        );
      }),
      t,
    );
    await NodeAssert.rejects(checkReader(server, "overbroad"));
    const state = {
      config: { ...config, server, vapid: { publicKey: "public" } },
      subscriptions: new Map(),
      save: () => {},
    };
    const service = createDelivery(state, async () => ({ statusCode: 201 }));
    service.ingest("subscribeAuthAccess", access);
    service.ingest("subscribeServerConfig", { type: "snapshot", config: { settings: {} } });
    service.ingest("orchestration.subscribeShell", { kind: "snapshot", snapshot: { threads: [] } });
    const push = await serve(createApi(state, service), t);
    const request = async (path, body, headers = {}) =>
      fetch(push + "/_t3-push/" + path, {
        method: "POST",
        headers: {
          origin,
          cookie: "t3_session=ok",
          "content-type": "application/json",
          ...headers,
        },
        body: JSON.stringify({ environmentId: "env", ...body }),
      });
    const post = async (...args) => (await request(...args)).status;
    const status = async (body = {}) => (await request("status", body)).json();
    const data = { ...prefs, subscription: subscription() };
    NodeAssert.equal(await post("status", {}, { origin: "https://bad.example" }), 403);
    NodeAssert.equal(await post("subscribe", data, { cookie: "t3_session=invalid" }), 401);
    NodeAssert.equal(await post("subscribe", { ...data, environmentId: "other" }), 409);
    data.revision = (await status()).revision;
    NodeAssert.equal(
      await post("subscribe", {
        ...data,
        subscription: { ...data.subscription, endpoint: "https://localhost/private" },
      }),
      400,
    );
    NodeAssert.equal(await post("subscribe", data), 200);
    const first = await status(data);
    NodeAssert.equal(first.matches, true);
    NodeAssert.equal((await status({ subscription: subscription() })).matches, false);
    NodeAssert.equal((await status()).active, true);
    NodeAssert.equal(
      await post("preferences", { ...prefs, revision: first.revision, sound: true }),
      200,
    );
    NodeAssert.equal(state.subscriptions.get("browser").sound, true);
    NodeAssert.equal(await post("unsubscribe", {}), 409);
    NodeAssert.equal(
      await post("unsubscribe", { revision: first.revision, reason: "manual" }),
      200,
    );
    NodeAssert.equal(state.subscriptions.size, 0);
    const cleared = await status();
    NodeAssert.equal(cleared.outcome.removed, "manual");
    NodeAssert.equal(await post("subscribe", data), 409);
    NodeAssert.equal(await post("subscribe", { ...data, revision: cleared.revision }), 200);
    const second = await status(data);
    NodeAssert.notEqual(first.revision, second.revision);
    for (const path of ["unsubscribe", "test", "preferences", "subscribe"]) {
      NodeAssert.equal(
        await post(path, { ...data, revision: first.revision, reason: "mode" }),
        409,
      );
    }
    NodeAssert.equal((await status()).active, true);
    const result = await (await request("test", { revision: second.revision })).json();
    NodeAssert.equal(result.accepted, true);
    NodeAssert.equal(result.outcome.status, 201);
    NodeAssert.equal(result.outcome.id, (await status()).outcome.id);
    NodeAssert.equal(await post("test", { revision: second.revision }), 429);
    NodeAssert.equal(
      await post("unsubscribe", { revision: second.revision, reason: "permission" }),
      200,
    );
    NodeAssert.equal((await status()).outcome.removed, "permission");
  },
);

NodeTest.test(
  "project metadata refreshes never forget initial completions or interrupt new ones",
  (t) => {
    const { snapshot, delivery, update, tick, sent } = harness(t);
    const refresh = () =>
      delivery.ingest("orchestration.subscribeShell", {
        kind: "snapshot",
        snapshot: { threads: [] },
        resolvedRepositoryIdentityRoots: ["repo"],
      });
    snapshot(done);
    refresh();
    update(done);
    tick();
    NodeAssert.equal(sent.length, 0);
    update({ ...done, latestRunId: "second" });
    refresh();
    tick();
    NodeAssert.equal(sent.length, 1);
  },
);

NodeTest.test(
  "late expiry cannot remove a replacement, and only redacted results survive",
  async (t) => {
    const pending = Promise.withResolvers();
    let staleRequest = true;
    const { delivery, subscriptions, device } = harness(t, async () => {
      if (staleRequest) return pending.promise;
      throw Object.assign(new Error("private"), { statusCode: 404 });
    });
    const stale = delivery.test("browser");
    const newer = { ...device, subscription: subscription() };
    subscriptions.set("browser", newer);
    pending.reject(Object.assign(new Error("private"), { statusCode: 410 }));
    NodeAssert.equal(await stale, false);
    NodeAssert.equal(subscriptions.get("browser"), newer);
    NodeAssert.equal(delivery.outcome("browser"), undefined);
    staleRequest = false;
    NodeAssert.equal(await delivery.test("browser"), false);
    NodeAssert.equal(subscriptions.size, 0);
    const result = delivery.outcome("browser");
    NodeAssert.deepEqual(Object.keys(result).sort(), ["at", "id", "kind", "removed", "status"]);
    NodeAssert.equal(result.removed, "endpoint-expired");
    NodeAssert.equal(result.status, 404);
  },
);

NodeTest.test(
  "remote tests do not replace one another and expose only the matching provider result",
  async (t) => {
    const packets = [];
    const { delivery } = harness(t, async (_sub, payload, options) => {
      const data = JSON.parse(payload);
      NodeAssert.equal(data.kind, "test");
      NodeAssert.equal(options.topic, data.tag);
      NodeAssert.equal(options.TTL, 60);
      packets.push(data);
      return { statusCode: 201 };
    });
    for (let i = 0; i < 2; i++) {
      NodeAssert.equal(await delivery.test("browser"), true);
      const trace = delivery.outcome("browser");
      NodeAssert.equal(trace.id, packets[i].id);
      NodeAssert.deepEqual(Object.keys(trace).sort(), ["at", "id", "kind", "status"]);
      NodeAssert.equal(trace.status, 201);
    }
    NodeAssert.notEqual(packets[0].tag, packets[1].tag);
  },
);
