import { getLocale } from "gt-react";
import type { OrchestrationV2ThreadShell } from "@t3tools/contracts/orchestrationV2";

import { getClientSettings, isClientSettingsHydrated } from "./hooks/useSettings";
import { notificationRegistration } from "./systemNotifications";
import {
  hasDesktopNotifications,
  hasNotificationSound,
  usesNotificationWorker,
} from "./threadNotifications";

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
  if (!response.ok) throw new Error("Push service unavailable");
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

export interface PushSetup {
  environmentId: string;
  registration: ServiceWorkerRegistration;
  publicKey: string;
  active: boolean;
}

export async function inspectWebPush(): Promise<PushSetup> {
  const info = await post("status", {});
  if (
    !info.ready ||
    typeof info.environmentId !== "string" ||
    typeof info.publicKey !== "string" ||
    Notification.permission !== "granted"
  )
    throw new Error("Push service unavailable");
  const registration = await notificationRegistration();
  if (!registration.pushManager) throw new Error("Push API unavailable");
  const subscription = await registration.pushManager.getSubscription();
  const active = Boolean(info.active && subscription);
  if (active) {
    localStorage.setItem(marker, info.environmentId);
    activeEnvironment = info.environmentId;
  } else {
    activeEnvironment = null;
    localStorage.removeItem(marker);
    if (info.active) await post("unsubscribe", { environmentId: info.environmentId });
    if (subscription) await subscription.unsubscribe();
  }
  return { ...info, registration, active };
}

export async function subscribeWebPush(setup: PushSetup) {
  // The registration and public key must already be available when the user taps.
  const subscription = await setup.registration.pushManager.subscribe({
    applicationServerKey: Uint8Array.from(
      atob(setup.publicKey.replaceAll("-", "+").replaceAll("_", "/")),
      (character) => character.charCodeAt(0),
    ),
    userVisibleOnly: true,
  });
  const value = preferences(setup.environmentId);
  try {
    if (!hasDesktopNotifications(getClientSettings().notificationMode)) throw new Error("Disabled");
    const result = await post("subscribe", { ...value, subscription: subscription.toJSON() });
    if (!result.active) throw new Error("Subscription refused");
    localStorage.setItem(marker, setup.environmentId);
    activeEnvironment = setup.environmentId;
    lastPreferences = JSON.stringify(value);
    if (!hasDesktopNotifications(getClientSettings().notificationMode))
      await disableWebPush(setup.environmentId);
  } catch (error) {
    await subscription.unsubscribe();
    throw error;
  }
}

export async function disableWebPush(environmentId: string) {
  activeEnvironment = null;
  lastPreferences = "";
  // Retry revocation on next launch if the LAN is unreachable.
  localStorage.setItem(marker, "remove:" + environmentId);
  const remote = post("unsubscribe", { environmentId });
  const local = notificationRegistration().then(async (registration) => {
    const sub = await registration.pushManager.getSubscription();
    if (sub) await sub.unsubscribe();
  });
  await Promise.all([remote, local]);
  localStorage.removeItem(marker);
}

export async function testWebPush(environmentId: string) {
  const result = await post("test", { environmentId }, 12000);
  if (!result.accepted) throw new Error("Test rejected");
}

export function syncWebPush(scope: ReadonlySet<string> | null, recheck = false) {
  if (!supportsWebPush()) return;
  projectScope = scope;
  syncing = syncing
    .then(async () => {
      const saved = localStorage.getItem(marker);
      if (!saved || !isClientSettingsHydrated()) return;
      if (saved.startsWith("remove:")) return disableWebPush(saved.slice(7));
      if (
        Notification.permission !== "granted" ||
        !hasDesktopNotifications(getClientSettings().notificationMode)
      ) {
        return disableWebPush(saved);
      }
      if (recheck || activeEnvironment !== saved) {
        const setup = await inspectWebPush();
        if (!setup.active || setup.environmentId !== saved) return;
      }
      const value = preferences(saved);
      const serialized = JSON.stringify(value);
      if (!recheck && serialized === lastPreferences) return;
      const result = await post("preferences", value);
      if (result.active) lastPreferences = serialized;
      else activeEnvironment = null;
    })
    .catch(() => {
      // Keep runtime notifications available while the companion is unreachable.
      activeEnvironment = null;
      lastPreferences = "";
    });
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
