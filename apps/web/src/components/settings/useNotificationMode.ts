import type { ClientSettings } from "@t3tools/contracts/settings";
import { useGT, useMessages } from "gt-react";
import { useState } from "react";

import { stopWebPushForMode } from "../../webPush";
import {
  enableSystemNotifications,
  showSystemNotification,
  usesNotificationWorker,
} from "../../systemNotifications";
import {
  hasDesktopNotifications,
  hasNotificationSound,
  playNotificationSound,
  unlockNotificationAudio,
} from "../../threadNotifications";
import { useScopedSettings, useUpdateScopedSettings } from "./useScopedSettings";

export function useNotificationMode() {
  const gt = useGT();
  const m = useMessages();
  const mode = useScopedSettings((settings) => settings.notificationMode);
  const updateSettings = useUpdateScopedSettings();
  const [permissionMessage, setPermissionMessage] = useState<string | null>(null);
  const [requesting, setRequesting] = useState(false);

  const setMode = async (value: ClientSettings["notificationMode"]) => {
    setPermissionMessage(null);
    const permission = hasDesktopNotifications(value) ? enableSystemNotifications(m) : null;
    if (hasNotificationSound(value)) unlockNotificationAudio();
    if (permission) {
      setRequesting(true);
      const error = await permission;
      setRequesting(false);
      if (error) {
        setPermissionMessage(error);
        return;
      }
    }
    if (!hasDesktopNotifications(value)) stopWebPushForMode();
    updateSettings({ notificationMode: value });
  };

  const testNotification = async () => {
    setPermissionMessage(null);
    setRequesting(true);
    const permission = enableSystemNotifications(m);
    const sound = hasNotificationSound(mode);
    if (sound) unlockNotificationAudio();
    const error = await permission;
    if (error) {
      setPermissionMessage(error);
    } else {
      const test = showSystemNotification(
        {
          title: "T3 Code",
          body: gt`Test notification`,
          tag: "t3-test",
          sound,
          href: () => "/settings/general",
          onClick: () => {
            test.close();
            window.focus();
          },
        },
        m,
      );
      const failure = await test.shown;
      if (failure) setPermissionMessage(failure);
      else if (sound && !usesNotificationWorker())
        void playNotificationSound("completion", () => true);
    }
    setRequesting(false);
  };

  return { mode, setMode, testNotification, requesting, permissionMessage };
}
