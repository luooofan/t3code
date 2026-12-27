import { useGT } from "gt-react";
import { useEffect, useState } from "react";
import {
  disableWebPush,
  inspectWebPush,
  subscribeWebPush,
  testWebPush,
  type PushSetup,
} from "../../webPush";
import { SettingsRow } from "./settingsLayout";
import { Button } from "../ui/button";

export function WebPushSettings() {
  const gt = useGT();
  const [setup, setSetup] = useState<PushSetup | null>(null);
  const [busy, setBusy] = useState(true);
  const [message, setMessage] = useState("");
  const unavailable = gt`Check the Web Push service on your Mac and retry.`;
  // oxlint-disable-next-line t3code/no-unreasoned-state-sync -- align PushManager and the paired service on mount before the subscription gesture
  useEffect(() => {
    let live = true;
    void inspectWebPush()
      .then(
        (value) => {
          if (live) setSetup(value);
        },
        () => {
          if (live) setMessage(unavailable);
        },
      )
      .finally(() => {
        if (live) setBusy(false);
      });
    return () => {
      live = false;
    };
  }, [unavailable]);

  const act = async (action: "enable" | "disable" | "test") => {
    if (!setup) return;
    setBusy(true);
    setMessage("");
    try {
      if (action === "test") {
        await testWebPush(setup.environmentId);
        setMessage(gt`Push service accepted the test. Check Notification Center.`);
      } else {
        if (action === "enable") await subscribeWebPush(setup);
        else await disableWebPush(setup.environmentId);
        setSetup({ ...setup, active: action === "enable" });
      }
    } catch {
      setMessage(gt`Web Push failed. Check permissions and the Mac service, then retry.`);
    } finally {
      setBusy(false);
    }
  };
  return (
    <SettingsRow
      title={gt`Web Push`}
      devicePreference
      description={gt`Lock screen alerts for this server require an online Mac. Thread titles stay private.`}
      status={message && <span role="status">{message}</span>}
      control={
        <div className="flex flex-wrap justify-end gap-2">
          {setup ? (
            <>
              <Button
                size="sm"
                variant="outline"
                disabled={busy}
                onClick={() => void act(setup.active ? "disable" : "enable")}
              >
                {setup.active ? gt`Disable Web Push` : gt`Enable Web Push`}
              </Button>
              {setup.active && (
                <Button
                  size="sm"
                  variant="outline"
                  disabled={busy}
                  onClick={() => void act("test")}
                >
                  {gt`Test Web Push`}
                </Button>
              )}
            </>
          ) : (
            !busy && (
              <Button
                size="sm"
                variant="outline"
                onClick={() => {
                  setBusy(true);
                  setMessage("");
                  void inspectWebPush()
                    .then(setSetup, () => setMessage(unavailable))
                    .finally(() => setBusy(false));
                }}
              >{gt`Retry`}</Button>
            )
          )}
        </div>
      }
    />
  );
}
