import type { AnyRouter } from "@tanstack/react-router";
import type { OrchestrationV2ThreadShell } from "@t3tools/contracts/orchestrationV2";
import { useGuideRunStore } from "./components/pullRequest/guide/guideRunStore";
import { subscribeClientSettingsHydration } from "./hooks/useSettings";
import { listenForSystemNotifications } from "./systemNotifications";
import { refreshWebPush, routeWebPush } from "./webPush";

// Keep ordinary alerts synchronous. Only a subscribed environment asks the sender for ownership.
export function presentUnlessPushed(
  environmentId: string,
  thread: OrchestrationV2ThreadShell,
  present: () => void,
) {
  const focused = document.visibilityState === "visible" && document.hasFocus();
  const delivery = routeWebPush(environmentId, thread, focused);
  if (!delivery) return present();
  return delivery.then((local) => {
    if (local) present();
  });
}

// A click can arrive in an existing window or start a new one without the original callbacks.
function selectGuide(url: URL) {
  if (url.pathname !== "/pull-requests") return;
  const key = new URLSearchParams(url.hash.slice(1)).get("t3-guide");
  if (key) useGuideRunStore.getState().showPageDetailTab(key, "guide");
}

export function startWebNotificationBridge(
  router: AnyRouter,
  forget: (tag: string, id: string) => void,
) {
  if (!window.desktopBridge) selectGuide(new URL(location.href));
  const stopMessages = listenForSystemNotifications((url) => {
    selectGuide(url);
    void router.navigate({ href: url.pathname + url.search });
  }, forget);

  const refresh = () => void refreshWebPush();
  const visible = () => {
    if (document.visibilityState === "visible") refresh();
  };
  const stopHydration = subscribeClientSettingsHydration(refresh);
  document.addEventListener("visibilitychange", visible);
  window.addEventListener("pageshow", refresh);
  window.addEventListener("online", refresh);
  window.addEventListener("focus", refresh);
  return () => {
    stopHydration();
    document.removeEventListener("visibilitychange", visible);
    window.removeEventListener("pageshow", refresh);
    window.removeEventListener("online", refresh);
    window.removeEventListener("focus", refresh);
    stopMessages();
  };
}
