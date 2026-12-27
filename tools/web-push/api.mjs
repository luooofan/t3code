import * as NodeHttp from "node:http";
import * as NodeCrypto from "node:crypto";
import { request, identify } from "./source.mjs";
import { serverOrigin } from "./storage.mjs";

function requireValid(ok, code = 400) {
  if (!ok) throw Object.assign(new Error("Invalid request"), { code });
}

function validateSubscription(input) {
  const { endpoint, keys } = input ?? {};
  requireValid(typeof endpoint === "string" && endpoint.length <= 2048);
  const url = URL.parse(endpoint);
  // Never expose an arbitrary outbound HTTP client on the LAN.
  requireValid(
    url?.protocol === "https:" &&
      !url.username &&
      !url.password &&
      !url.port &&
      !url.hash &&
      url.pathname.length > 1 &&
      (url.hostname.endsWith(".push.apple.com") ||
        url.hostname === "fcm.googleapis.com" ||
        url.hostname === "updates.push.services.mozilla.com"),
  );
  requireValid(/^[\w-]{87}$/.test(keys?.p256dh) && /^[\w-]{22}$/.test(keys?.auth));
  try {
    NodeCrypto.ECDH.convertKey(Buffer.from(keys.p256dh, "base64url"), "prime256v1");
  } catch {
    requireValid(false);
  }
  return { endpoint: url.href, keys: { auth: keys.auth, p256dh: keys.p256dh } };
}

function preferences(input) {
  const { projects, onlyNeeded, sound, locale } = input;
  requireValid(
    projects === null ||
      (Array.isArray(projects) &&
        projects.length <= 1000 &&
        projects.every((item) => typeof item === "string" && item.length <= 256)),
  );
  requireValid(
    typeof onlyNeeded === "boolean" &&
      typeof sound === "boolean" &&
      typeof locale === "string" &&
      /^[a-zA-Z-]{2,16}$/.test(locale),
  );
  return { projects, onlyNeeded, sound, locale };
}

async function sessionId(req, config) {
  const cookie = (req.headers.cookie ?? "")
    .split(";")
    .map((s) => s.trim())
    .filter((s) => /^t3_(?:dev_)?session(?:_\w+)?=/.test(s))
    .join("; ");
  requireValid(cookie, 401);
  const origin = serverOrigin(config);
  requireValid((await identify(origin)) === config.environmentId, 503);
  const session = await request(origin, "/api/auth/session", { cookie });
  requireValid(
    session.authenticated &&
      session.sessionId &&
      session.sessionMethod === "browser-session-cookie" &&
      (session.permissions ?? session.scopes)?.includes("orchestration:read"),
    401,
  );
  return session.sessionId;
}

export function createApi({ config, subscriptions, save }, delivery) {
  const lastTest = new Map();
  const lastCheck = new Map();
  // A version names an exact subscription generation, even when WebKit reuses an endpoint.
  // Older, unversioned clients must never be able to delete a replacement on focus.
  const versions = new Map();
  function version(id, device) {
    const prior = versions.get(id);
    if (device) {
      versions.delete(id);
      device.revision ??= NodeCrypto.randomUUID();
      return device.revision;
    }
    if (prior) return prior;
    const revision = NodeCrypto.randomUUID();
    versions.set(id, revision);
    return revision;
  }
  const handle = async (req, res) => {
    if (req.url === "/health" && req.method === "GET") return { ready: delivery.ready() };
    requireValid(
      req.method === "POST" &&
        req.headers.origin === config.origin &&
        req.headers["content-type"] === "application/json",
      403,
    );
    const chunks = [];
    let bytes = 0;
    for await (const chunk of req) {
      bytes += chunk.length;
      requireValid(bytes <= 65536, 413);
      chunks.push(chunk);
    }
    const body = JSON.parse(Buffer.concat(chunks).toString());
    requireValid(body && typeof body === "object");
    const id = await sessionId(req, config);
    const current = subscriptions.get(id);
    const active = !!current;
    const environmentId = config.environmentId;
    const revision = version(id, current);
    if (req.url === "/_t3-push/status") {
      const local = body.subscription;
      const saved = current?.subscription;
      const device = ["default", "denied", "worker", "unreadable", "present", "missing"].includes(
        body.device,
      )
        ? body.device
        : "unknown";
      const matches = !!(
        saved &&
        local &&
        saved.endpoint === local.endpoint &&
        saved.keys.p256dh === local.keys?.p256dh &&
        saved.keys.auth === local.keys?.auth
      );
      const state = [device, active ? "saved" : "absent", matches ? "matched" : "unconfirmed"].join(
        " ",
      );
      if (lastCheck.get(id) !== state) {
        console.info("Web Push", new Date().toISOString(), "check", state);
        lastCheck.set(id, state);
      }
      return {
        revision,
        matches,
        outcome: delivery.outcome(id),
        environmentId,
        publicKey: config.vapid.publicKey,
        active,
        ready: delivery.ready() && delivery.valid(id),
      };
    }
    requireValid(body.environmentId === environmentId, 409);
    if (req.url !== "/_t3-push/route") requireValid(body.revision === revision, 409);
    if (req.url === "/_t3-push/unsubscribe") {
      requireValid(["manual", "mode", "permission"].includes(body.reason));
      delivery.forget(id, body.reason);
      versions.delete(id);
      return { active: false, revision: version(id) };
    }
    requireValid(delivery.ready() && delivery.valid(id), 503);
    switch (req.url) {
      case "/_t3-push/subscribe": {
        const subscription = validateSubscription(body.subscription);
        for (const [owner, device] of subscriptions) {
          requireValid(owner === id || device.subscription.endpoint !== subscription.endpoint, 409);
        }
        const device = { subscription, ...preferences(body), revision: NodeCrypto.randomUUID() };
        subscriptions.set(id, device);
        save();
        return { active: true, revision: version(id, device) };
      }
      case "/_t3-push/preferences": {
        if (current) {
          Object.assign(current, preferences(body));
          save();
        }
        return { active };
      }
      case "/_t3-push/route": {
        requireValid(
          typeof body.key === "string" &&
            body.key.length <= 1024 &&
            typeof body.focused === "boolean",
        );
        return { local: delivery.route(id, body.key, body.focused) };
      }
      case "/_t3-push/test": {
        requireValid(active, 409);
        const now = Date.now();
        requireValid(!(lastTest.get(id) > now), 429);
        lastTest.set(id, now + 10_000);
        // Return this attempt's redacted result, even if a thread push finished meanwhile.
        const result = await delivery.testResult(id);
        requireValid(subscriptions.has(id), 410);
        requireValid(subscriptions.get(id) === current, 409);
        requireValid(result, 503);
        if (!result.accepted) res.statusCode = 502;
        return result;
      }
      default:
        requireValid(false, 404);
    }
  };
  return NodeHttp.createServer({ requestTimeout: 15000 }, async (req, res) => {
    res.setHeader("cache-control", "no-store");
    res.setHeader("content-type", "application/json");
    try {
      res.end(JSON.stringify(await handle(req, res)));
    } catch (error) {
      res.statusCode = Number.isInteger(error.code)
        ? error.code
        : error instanceof SyntaxError
          ? 400
          : 503;
      res.end('{"error":true}');
    }
  });
}
