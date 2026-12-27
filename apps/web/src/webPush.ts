import { getLocale } from "gt-react";
import type { OrchestrationV2ThreadShell } from "@t3tools/contracts/orchestrationV2";

import { getClientSettings, isClientSettingsHydrated } from "./hooks/useSettings";
import {
  pushRegistration,
  readPushSubscription,
  usesNotificationWorker,
} from "./systemNotifications";
import { hasDesktopNotifications, hasNotificationSound } from "./threadNotifications";

const marker = "t3code:web-push:v1";
let projectScope: ReadonlySet<string> | null = null;
let activeEnvironment: string | null = null;
let lastPreferences = "";
let syncing = Promise.resolve();

export function supportsWebPush() {
  return (
    usesNotificationWorker() &&
    typeof PushManager !== "undefined" &&
    typeof Notification !== "undefined" &&
    window.isSecureContext
  );
}

async function post(action: string, body: object, timeout = 8000) {
  const response = await fetch("/_t3-push/" + action, {
    method: "POST",
    credentials: "same-origin",
    redirect: "error",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
    signal: AbortSignal.timeout(timeout),
  });
  // A gateway rejection is a completed test with a diagnostic, unlike a proxy's bare 502.
  if (action === "test" && response.status === 502) {
    const result = await response.json().catch(() => null);
    const outcome = result?.outcome;
    if (
      result?.accepted === false &&
      outcome?.kind === "test" &&
      (outcome.status === 0 || outcome.status >= 400) &&
      outcome.reason
    )
      return result;
  }
  if (!response.ok) throw pushError(response.status);
  return response.json();
}

function preferences(environmentId: string) {
  const { notificationMode, notificationsOnlyWhenNeeded } = getClientSettings();
  const prefix = environmentId + ":";
  return {
    environmentId,
    locale: getLocale() || "en",
    onlyNeeded: notificationsOnlyWhenNeeded,
    sound: hasNotificationSound(notificationMode),
    projects:
      projectScope === null
        ? null
        : [...projectScope]
            .filter((key) => key.startsWith(prefix))
            .map((key) => key.slice(prefix.length))
            .sort(),
  };
}

interface Target {
  environmentId: string;
  revision: string;
}

interface Outcome {
  id?: string;
  at: number;
  status?: number;
  kind: "test" | "event" | "remove";
  reason?: "BadWebPushTopic" | "provider-rejected" | "send-failed";
  removed?: "endpoint-expired" | "manual" | "mode" | "permission";
}

interface Remote extends Target {
  ready: boolean;
  active: boolean;
  matches: boolean;
  publicKey: string;
  outcome?: Outcome;
}

type State =
  | "checking"
  | "enabled"
  | "off"
  | "permission"
  | "denied"
  | "worker"
  | "unreadable"
  | "missing"
  | "unlinked"
  | "mismatch"
  | "expired"
  | "stopping"
  | "unavailable"
  | "upgrade"
  | "pairing";

interface Snapshot {
  state: State;
  remote?: Remote;
  registration?: ServiceWorkerRegistration | undefined;
  local?: PushSubscription | null | undefined;
  busy?: boolean;
  error?: number | undefined;
}

const revisionKey = marker + ":revision";
const listeners = new Set<() => void>();
let snapshot: Snapshot = { state: "checking" };
let generation = 0;
let checking: Promise<void> | undefined;
let stopAfterAction = false;

export const webPushSnapshot = () => snapshot;

export function watchWebPush(listener: () => void) {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

function publish(value: Snapshot) {
  snapshot = value;
  for (const listener of listeners) listener();
}

function remember(target: Target) {
  localStorage.setItem(revisionKey, target.revision);
  localStorage.setItem(marker, target.environmentId);
  activeEnvironment = target.environmentId;
}

function pushError(status: number) {
  return Object.assign(new Error("Web Push request failed"), { status });
}

function errorStatus(error: unknown) {
  return error instanceof Error && "status" in error && typeof error.status === "number"
    ? error.status
    : 0;
}

function targetOf({ environmentId, revision }: Target) {
  return { environmentId, revision };
}

async function inspectWebPush(): Promise<Snapshot> {
  // Read the subscription on the exact registration that acknowledged the push protocol.
  // A negative read is never consent to cancel or replace a device.
  const permission = Notification.permission;
  let registration: ServiceWorkerRegistration | undefined;
  let local: PushSubscription | null | undefined;
  if (permission === "granted") {
    registration = await pushRegistration().catch(() => undefined);
    if (registration) {
      try {
        local = await readPushSubscription(registration);
      } catch {
        // Keep the difference between a missing subscription and a failed read.
      }
    }
  }
  const device =
    permission !== "granted"
      ? permission
      : !registration
        ? "worker"
        : local === undefined
          ? "unreadable"
          : local
            ? "present"
            : "missing";
  const remote: Remote = await post("status", { device, subscription: local?.toJSON() });
  if (!remote.revision || !remote.environmentId || !remote.publicKey) return { state: "upgrade" };
  const info = { remote, registration, local };
  if (permission !== "granted")
    return { ...info, state: permission === "denied" ? "denied" : "permission" };
  if (!registration) return { ...info, state: "worker" };
  if (local === undefined) return { ...info, state: "unreadable" };
  if (!remote.ready) return { ...info, state: "unavailable" };
  if (
    (!remote.active && remote.outcome?.removed === "endpoint-expired") ||
    (local?.expirationTime != null && local.expirationTime <= Date.now())
  )
    return { ...info, state: "expired" };
  if (!local) return { ...info, state: remote.active ? "missing" : "off" };
  if (!remote.active) return { ...info, state: "unlinked" };
  return { ...info, state: remote.matches ? "enabled" : "mismatch" };
}

function savedTarget() {
  const saved = localStorage.getItem(marker);
  const revision = localStorage.getItem(revisionKey);
  return saved && revision ? { environmentId: saved.replace(/^remove:/, ""), revision } : null;
}

async function stop(
  target: Target,
  reason: "manual" | "mode" | "permission",
  local?: PushSubscription | null,
) {
  const pending = "remove:" + target.environmentId;
  localStorage.setItem(revisionKey, target.revision);
  localStorage.setItem(marker, pending);
  activeEnvironment = null;
  lastPreferences = "";
  const stillPending = () =>
    localStorage.getItem(marker) === pending && savedTarget()?.revision === target.revision;
  try {
    await post("unsubscribe", { ...targetOf(target), reason });
  } catch (error) {
    // Honor a deliberate opt-out even if the device has left the LAN. Retain the
    // guarded Mac removal for the next connection. A stale revision must do nothing.
    if (local && stillPending() && errorStatus(error) !== 409) await local.unsubscribe();
    throw error;
  }
  // Never fetch and unsubscribe whatever happens to be registered after a slow request.
  if (!stillPending()) return;
  localStorage.removeItem(marker);
  localStorage.removeItem(revisionKey);
  if (local) await local.unsubscribe();
}

async function check(epoch: number) {
  const saved = localStorage.getItem(marker);
  const prior = localStorage.getItem(revisionKey);
  const value = await inspectWebPush();
  if (
    epoch !== generation ||
    saved !== localStorage.getItem(marker) ||
    prior !== localStorage.getItem(revisionKey)
  )
    return;
  const remote = value.remote;
  activeEnvironment = null;
  if (remote) {
    const pending = saved === "remove:" + remote.environmentId;
    // Only replay an explicit stop against its original revision. Old releases
    // left unversioned remove markers, which require fresh confirmation.
    const denied = value.state === "denied" && Notification.permission === "denied";
    if (pending || denied) {
      if (
        remote.active &&
        (pending
          ? prior === remote.revision
          : saved === remote.environmentId && (!prior || prior === remote.revision))
      ) {
        // A pending remote stop cannot revoke an unrelated browser subscription.
        await perform(
          "disable",
          remote.matches ? value : { ...value, local: null },
          denied ? "permission" : "mode",
        );
        return;
      }
      if (pending && remote.active) value.state = "stopping";
    } else if (value.state === "enabled") {
      remember(remote);
    } else if (
      remote.active &&
      saved === remote.environmentId &&
      remote.ready &&
      value.state === "missing"
    ) {
      // Keep routing through the previously confirmed subscription during a transient null.
      activeEnvironment = saved;
    }
  }
  publish(value);
}

function refresh() {
  if (snapshot.busy) return;
  if (checking) return checking;
  const epoch = ++generation;
  checking = check(epoch)
    .catch((error) => {
      if (epoch !== generation) return;
      activeEnvironment = null;
      const code = errorStatus(error);
      publish({ state: code === 401 || code === 403 ? "pairing" : "unavailable", error: code });
    })
    .finally(() => {
      if (epoch === generation) checking = undefined;
    });
  return checking;
}

export function refreshWebPush() {
  return syncWebPush(projectScope, true);
}

export function syncWebPush(scope: ReadonlySet<string> | null, recheck = false) {
  projectScope = scope;
  if (!supportsWebPush() || !isClientSettingsHydrated()) return;
  if (!listeners.size && !localStorage.getItem(marker)) return;
  const pending = recheck || !snapshot.remote ? refresh() : undefined;
  return Promise.resolve(pending).then(() => {
    const { remote, state, busy } = snapshot;
    if (
      !remote ||
      busy ||
      state !== "enabled" ||
      !isClientSettingsHydrated() ||
      !hasDesktopNotifications(getClientSettings().notificationMode)
    )
      return;
    const value = { ...preferences(remote.environmentId), revision: remote.revision };
    const serialized = JSON.stringify(value);
    if (!recheck && serialized === lastPreferences) return;
    lastPreferences = serialized;
    syncing = syncing
      .then(async () => {
        if (lastPreferences !== serialized || snapshot.remote?.revision !== remote.revision) return;
        await post("preferences", value);
      })
      .catch(() => {
        if (lastPreferences === serialized) lastPreferences = "";
      });
    return syncing;
  });
}

async function perform(
  action: "enable" | "disable" | "test",
  value: Snapshot,
  reason: "manual" | "mode" | "permission",
) {
  const { remote, registration, local } = value;
  if (!remote || snapshot.busy) return;
  ++generation;
  checking = undefined;
  publish({ ...value, busy: true, error: undefined });
  let failure: number | undefined;
  try {
    if (action === "enable") {
      if (
        !registration ||
        !isClientSettingsHydrated() ||
        !hasDesktopNotifications(getClientSettings().notificationMode)
      )
        throw pushError(409);
      // subscribe() must run synchronously in the original click, including recovery.
      const subscription = await registration.pushManager.subscribe({
        applicationServerKey: Uint8Array.from(
          atob(remote.publicKey.replaceAll("-", "+").replaceAll("_", "/")),
          (character) => character.charCodeAt(0),
        ),
        userVisibleOnly: true,
      });
      if (stopAfterAction && !remote.active) {
        if (!local) await subscription.unsubscribe();
        throw pushError(409);
      }
      const result = await post("subscribe", {
        ...preferences(remote.environmentId),
        revision: remote.revision,
        subscription: subscription.toJSON(),
      });
      if (!result.active || !result.revision) throw pushError(409);
      remember({ environmentId: remote.environmentId, revision: result.revision });
      publish({
        state: "enabled",
        busy: true,
        local: subscription,
        registration,
        remote: { ...remote, revision: result.revision, active: true, matches: true },
      });
    } else if (action === "disable") {
      await stop(remote, reason, local);
      publish({ state: reason === "permission" ? "denied" : "off", busy: true });
    } else {
      const result = await post("test", targetOf(remote), 12000);
      if (!result.accepted && !result.outcome?.reason) throw pushError(502);
      publish({ ...value, busy: true, remote: { ...remote, outcome: result.outcome } });
    }
  } catch (error) {
    // A failed upload may have reused an existing subscription. Never unsubscribe it here.
    failure = errorStatus(error);
  }
  publish({ ...snapshot, busy: false, error: failure });
  if (stopAfterAction) {
    stopAfterAction = false;
    return stopWebPushForMode();
  }
  if (action !== "test" || failure === 410 || failure === 409 || failure === 502) {
    if (failure !== undefined && action === "disable") {
      publish({ ...snapshot, state: "stopping" });
      return;
    }
    await refresh();
    if (failure !== undefined) publish({ ...snapshot, error: failure });
  }
}

export function webPushAction(action: "enable" | "disable" | "test") {
  return perform(action, snapshot, "manual");
}

// Called only by an explicit user selection, never by a hydrated default or a focus check.
export function stopWebPushForMode() {
  if (!supportsWebPush()) return;
  if (snapshot.busy) {
    stopAfterAction = true;
    return;
  }
  if (snapshot.remote?.active) {
    void perform("disable", snapshot, "mode");
  } else {
    const saved = localStorage.getItem(marker);
    if (!saved || saved.startsWith("remove:")) return;
    const target = savedTarget();
    const epoch = ++generation;
    checking = undefined;
    if (target) {
      void stop(target, "mode").catch(() => {
        if (generation === epoch) publish({ state: "stopping" });
      });
      return;
    }
    // The original release stored only the environment. Resolve its revision before
    // honoring an explicit mode switch during the first load after upgrading.
    void inspectWebPush()
      .then((value) => {
        if (
          generation === epoch &&
          localStorage.getItem(marker) === saved &&
          !savedTarget() &&
          value.remote?.environmentId === saved &&
          value.remote.active
        ) {
          return perform("disable", value, "mode");
        }
      })
      .catch(() => {
        if (generation === epoch) publish({ state: "stopping" });
      });
  }
}

/** Returns undefined for ordinary clients so their notification path stays synchronous. */
export function routeWebPush(
  environmentId: string,
  thread: OrchestrationV2ThreadShell,
  focused: boolean,
) {
  if (activeEnvironment !== environmentId) return;
  const pending = thread.pendingRuntimeRequest;
  const kind = pending ? "request" : thread.status;
  const id = pending?.id ?? thread.latestRunId;
  if (!id || (!pending && kind !== "failed" && kind !== "completed")) return;
  return post("route", { environmentId, focused, key: JSON.stringify([thread.id, kind, id]) }, 1500)
    .then((result) => result.local !== false)
    .catch(() => true);
}
