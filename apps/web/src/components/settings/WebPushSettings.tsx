import { useGT, getLocale } from "gt-react";
import { useEffect, useState, useSyncExternalStore } from "react";
import { useClientSettingsHydrated } from "../../hooks/useSettings";
import { refreshWebPush, watchWebPush, webPushAction, webPushSnapshot } from "../../webPush";
import { SettingsRow } from "./settingsLayout";
import { Button } from "../ui/button";

interface Receipt {
  at: number;
  id: string;
  stage: "received" | "shown" | "failed" | "denied";
}

// Read locally even if the Mac is unreachable. Never infer a negative receipt from missing data.
function readReceipt(onRead: (value: Receipt) => void) {
  try {
    const open = indexedDB.open("t3-push-receipts", 1);
    open.onupgradeneeded = () => open.result.createObjectStore("latest");
    open.onsuccess = () => {
      const db = open.result;
      const request = db.transaction("latest").objectStore("latest").get("push");
      request.onsuccess = () => {
        const result: Receipt | undefined = request.result;
        if (result && /^[a-f0-9-]{36}$/i.test(result.id)) onRead(result);
      };
      db.close();
    };
  } catch {
    // The OS may restrict storage independently of notification permission.
  }
}

function stamp(value: { at: number; id?: string }) {
  return (
    new Date(value.at).toLocaleString(getLocale(), {
      month: "numeric",
      day: "numeric",
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
      hour12: false,
    }) + (value.id ? " · #" + value.id.slice(0, 8) : "")
  );
}

export function WebPushSettings() {
  const gt = useGT();
  const hydrated = useClientSettingsHydrated();
  const snapshot = useSyncExternalStore(watchWebPush, webPushSnapshot);
  const { state, remote, local, error, busy } = snapshot;
  const [receipt, setReceipt] = useState<Receipt>();
  // oxlint-disable-next-line t3code/no-unreasoned-state-sync -- probe the active worker and the Mac after device settings hydrate.
  useEffect(() => {
    if (hydrated) void refreshWebPush();
  }, [hydrated]);
  // oxlint-disable-next-line t3code/no-unreasoned-state-sync -- read the worker’s local record on mount and after push or recheck.
  useEffect(() => {
    let live = true;
    const read = () =>
      readReceipt((result) => {
        if (live) setReceipt(result);
      });
    const onMessage = (event: MessageEvent) => {
      if (event.data?.type === "t3-push-receipt") read();
    };
    read();
    const stop = watchWebPush(read);
    navigator.serviceWorker?.addEventListener?.("message", onMessage);
    return () => {
      live = false;
      stop();
      navigator.serviceWorker?.removeEventListener?.("message", onMessage);
    };
  }, []);
  const labels = {
    checking: gt`Checking subscription…`,
    enabled: gt`Enabled on this device and Mac.`,
    off: gt`Web Push is off.`,
    permission: gt`Permission is uncertain. Check system settings and retry.`,
    denied: gt`Notifications blocked. Allow them in system settings, then retry.`,
    worker: gt`Push worker not ready. Reload the app and retry.`,
    unreadable: gt`Could not read the device subscription. Retry.`,
    missing: gt`Mac subscription saved. Device not confirmed. Retry or reconnect.`,
    unlinked: gt`Only this device has a subscription. Reconnect to the Mac.`,
    mismatch: gt`Subscriptions differ. Reconnect this device.`,
    expired: local
      ? gt`Subscription expired. Disable Web Push, then enable it again.`
      : gt`Subscription expired. Reconnect this device.`,
    stopping: gt`Turn-off not confirmed. Check the Mac and retry.`,
    unavailable: gt`Check the Web Push service on your Mac and retry.`,
    upgrade: gt`Update the Mac Web Push service and retry.`,
    pairing: gt`Check your pairing and site access, then retry.`,
  };
  const canEnable =
    state === "off" ||
    state === "missing" ||
    state === "unlinked" ||
    state === "mismatch" ||
    (state === "expired" && !local);
  const canDisable = !!(remote?.active || local);
  const pairingError = error === 401 || error === 403;
  const outcome = error === undefined ? remote?.outcome : undefined;
  const accepted = outcome?.status !== undefined && outcome.status >= 200 && outcome.status < 300;
  // Keep the local record available offline. A rejected attempt cannot own an earlier receipt.
  const showReceipt = !remote || (error === undefined && (!outcome || accepted));
  const unknown = gt`Worker receipt unknown`;
  const stages = {
    received: gt`Worker received the push. Display result unknown.`,
    shown: gt`Display request succeeded. Check Notification Center.`,
    failed: gt`Display request failed. Check notification settings.`,
    denied: gt`Notifications blocked. Allow them in system settings, then retry.`,
  };
  return (
    <SettingsRow
      title={gt`Web Push`}
      devicePreference
      description={gt`Lock screen alerts for this server require an online Mac. Thread titles stay private.`}
      status={
        <span aria-live="polite" className="flex flex-col gap-1 text-xs">
          {!pairingError && (error === undefined || state !== "unavailable") && (
            <span className="text-foreground">{labels[state]}</span>
          )}
          {error !== undefined && (
            <span>
              {error === 429
                ? gt`Wait 10 seconds before testing again.`
                : pairingError
                  ? labels.pairing
                  : error === 502 || error === 503 || error === 0
                    ? labels.unavailable
                    : gt`Web Push failed. Check permissions and the Mac service, then retry.`}
              {error > 0 && " (HTTP " + error + ")"}
            </span>
          )}
          {outcome && (
            <span>
              {outcome.kind === "remove"
                ? gt`Subscription removed`
                : outcome.kind === "test"
                  ? gt`Test Web Push`
                  : gt`Thread notifications`}
              {" · "}
              {stamp(outcome)}
              {outcome.status === 0
                ? " · " + gt`Send failed`
                : outcome.status
                  ? " · HTTP\u00a0" + outcome.status
                  : ""}
              {outcome.removed ? " · " + outcome.removed : ""}
              {accepted && " · " + gt`Push service accepted the request.`}
              {accepted && outcome.id && outcome.id !== receipt?.id && " · " + unknown}
              {outcome.status !== undefined &&
                outcome.status >= 400 &&
                !outcome.removed &&
                (outcome.reason === "BadWebPushTopic"
                  ? " · " +
                    outcome.reason +
                    " · " +
                    gt`The push service rejected the topic. Update the Mac sender. Your subscription is still active.`
                  : " · " + gt`Send failed`)}
            </span>
          )}
          {receipt && showReceipt && (
            <span>
              {gt`Worker`}
              {" · "}
              {stamp(receipt)}
              {" · "}
              {stages[receipt.stage]}
            </span>
          )}
        </span>
      }
      control={
        <div className="flex max-w-64 flex-wrap justify-end gap-2">
          {canEnable && (
            <Button
              size="sm"
              variant="outline"
              disabled={busy}
              onClick={() => void webPushAction("enable")}
            >
              {state === "off" ? gt`Enable Web Push` : gt`Reconnect`}
            </Button>
          )}
          {state === "enabled" && (
            <Button
              size="sm"
              variant="outline"
              disabled={busy}
              onClick={() => void webPushAction("test")}
            >{gt`Test Web Push`}</Button>
          )}
          {canDisable && (
            <Button
              size="sm"
              variant="outline"
              disabled={busy}
              onClick={() => void webPushAction("disable")}
            >{gt`Disable Web Push`}</Button>
          )}
          <Button
            size="sm"
            variant="ghost"
            disabled={busy || !hydrated}
            onClick={() => void refreshWebPush()}
          >{gt`Refresh`}</Button>
        </div>
      }
    />
  );
}
