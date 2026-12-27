import * as NodeCrypto from "node:crypto";
import * as NodeFS from "node:fs";
import * as NodePath from "node:path";
import { generateVAPIDKeys } from "web-push";

export function loopback(value) {
  const url = new URL(value);
  if (
    !["127.0.0.1", "[::1]", "localhost"].includes(url.hostname) ||
    !["http:", "https:"].includes(url.protocol) ||
    value !== url.origin
  ) {
    throw new Error("Use the local T3 loopback origin, with no path.");
  }
  return url.origin;
}

export function serverOrigin(config) {
  return loopback(
    config.runtime ? JSON.parse(NodeFS.readFileSync(config.runtime, "utf8")).origin : config.server,
  );
}

export function initialize(dir, options, token) {
  const { origin, contact, port, environmentId } = options;
  const url = new URL(origin);
  if (origin !== url.origin || (url.protocol !== "https:" && !loopback(origin)))
    throw new Error("Invalid public origin");
  if (!/^mailto:[^\s@]+@[^\s@]+$/.test(contact) && !/^https:\/\//.test(contact))
    throw new Error("Set a VAPID contact URL or mailto address");
  if (
    !Number.isInteger(port) ||
    port < 1 ||
    port > 65535 ||
    !environmentId ||
    !token ||
    /\s/.test(token)
  ) {
    throw new Error("Check the port, environment and scoped token on stdin");
  }
  NodeFS.mkdirSync(dir, { recursive: true, mode: 0o700 });
  if (NodeFS.statSync(dir).mode & 0o077)
    throw new Error("The private state directory must have mode 0700");
  const config = {
    ...options,
    token,
    vapid: { subject: contact, ...generateVAPIDKeys() },
    storageKey: NodeCrypto.randomBytes(32).toString("base64"),
  };
  NodeFS.writeFileSync(NodePath.join(dir, "config.json"), JSON.stringify(config), {
    flag: "wx",
    mode: 0o600,
  });
}

// The database contains endpoint capabilities. Keep the key separate from the encrypted file.
export function loadState(dir) {
  const path = NodePath.join(dir, "config.json");
  if ((NodeFS.statSync(dir).mode | NodeFS.statSync(path).mode) & 0o077)
    throw new Error("Private state permissions required");
  const config = JSON.parse(NodeFS.readFileSync(path, "utf8"));
  const file = NodePath.join(dir, "subscriptions.bin");
  const key = Buffer.from(config.storageKey, "base64");
  let subscriptions = new Map();
  try {
    const data = NodeFS.readFileSync(file);
    const cipher = NodeCrypto.createDecipheriv("aes-256-gcm", key, data.subarray(0, 12));
    cipher.setAuthTag(data.subarray(12, 28));
    const clear = Buffer.concat([cipher.update(data.subarray(28)), cipher.final()]);
    subscriptions = new Map(JSON.parse(clear.toString("utf8")));
  } catch (error) {
    if (error.code !== "ENOENT") throw error;
  }
  const save = () => {
    const nonce = NodeCrypto.randomBytes(12);
    const cipher = NodeCrypto.createCipheriv("aes-256-gcm", key, nonce);
    const body = Buffer.concat([cipher.update(JSON.stringify([...subscriptions])), cipher.final()]);
    const tmp = file + ".tmp";
    NodeFS.writeFileSync(tmp, Buffer.concat([nonce, cipher.getAuthTag(), body]), { mode: 0o600 });
    NodeFS.renameSync(tmp, file);
  };
  return { config, subscriptions, save };
}
