import { useGT, useMessages } from "gt-react";

import { supportsWebPush } from "../../webPush";
import { WebPushSettings } from "./WebPushSettings";
import { isElectron } from "../../env";
import { Button } from "../ui/button";
import { hasDesktopNotifications, NOTIFICATION_MODE_LABELS } from "../../threadNotifications";
import { Select, SelectItem, SelectPopup, SelectTrigger, SelectValue } from "../ui/select";
import { SettingsRow } from "./settingsLayout";
import { useSearchableSetting } from "./settingsSearch";
import { useNotificationMode } from "./useNotificationMode";

export function NotificationSettings() {
  const searchableSetting = useSearchableSetting();
  const gt = useGT();
  const m = useMessages();
  const { mode, setMode, testNotification, requesting, permissionMessage } = useNotificationMode();

  return (
    <>
      <SettingsRow
        {...searchableSetting("thread-notifications")}
        description={gt`System alerts when a thread finishes, fails, or needs input or approval. Applies to this device while T3 Code is open.`}
        status={permissionMessage && <span role="status">{permissionMessage}</span>}
        control={
          <div className="flex w-full flex-col items-end gap-2 sm:w-auto">
            <Select
              value={mode}
              disabled={requesting}
              onValueChange={async (value) => {
                if (
                  value !== "off" &&
                  value !== "notifications" &&
                  value !== "sound" &&
                  value !== "notifications-and-sound"
                )
                  return;
                await setMode(value);
              }}
            >
              <SelectTrigger
                size="sm"
                className="w-full sm:w-56"
                aria-label={gt`Thread notifications`}
              >
                <SelectValue>{m(NOTIFICATION_MODE_LABELS[mode])}</SelectValue>
              </SelectTrigger>
              <SelectPopup align="end" alignItemWithTrigger={false}>
                {Object.entries(NOTIFICATION_MODE_LABELS).map(([value, label]) => (
                  <SelectItem key={value} hideIndicator value={value}>
                    {m(label)}
                  </SelectItem>
                ))}
              </SelectPopup>
            </Select>
            {!isElectron && hasDesktopNotifications(mode) && (
              <Button size="sm" variant="outline" disabled={requesting} onClick={testNotification}>
                {gt`Test notification`}
              </Button>
            )}
          </div>
        }
      />
      {hasDesktopNotifications(mode) && supportsWebPush() && <WebPushSettings />}
    </>
  );
}
