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
  const handle = async (req) => {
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
    if (req.url === "/_t3-push/status") {
      return {
        environmentId,
        publicKey: config.vapid.publicKey,
        active,
        ready: delivery.ready() && delivery.valid(id),
      };
    }
    requireValid(body.environmentId === environmentId, 409);
    if (req.url === "/_t3-push/unsubscribe") {
      delivery.forget(id);
      return { active: false };
    }
    requireValid(delivery.ready() && delivery.valid(id), 503);
    switch (req.url) {
      case "/_t3-push/subscribe": {
        const subscription = validateSubscription(body.subscription);
        for (const [owner, device] of subscriptions) {
          requireValid(owner === id || device.subscription.endpoint !== subscription.endpoint, 409);
        }
        subscriptions.set(id, { subscription, ...preferences(body) });
        save();
        return { active: true };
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
        requireValid(await delivery.test(id), 502);
        return { accepted: true };
      }
      default:
        requireValid(false, 404);
    }
  };
  return NodeHttp.createServer({ requestTimeout: 15000 }, async (req, res) => {
    res.setHeader("cache-control", "no-store");
    res.setHeader("content-type", "application/json");
    try {
      res.end(JSON.stringify(await handle(req)));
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
