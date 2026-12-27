import type { AnyRouter } from "@tanstack/react-router";
import { stubGlobal } from "../test/render";
import { __setClientSettingsForTests, getClientSettings } from "./hooks/useSettings";
import { expect, it, vi } from "vite-plus/test";
import { useGuideRunStore } from "./components/pullRequest/guide/guideRunStore";
import { startWebNotificationBridge } from "./webNotificationBridge";
import { refreshWebPush, watchWebPush } from "./webPush";

it("restores a guide on Worker click and detaches listeners when the coordinator stops", async () => {
  const settings = getClientSettings();
  __setClientSettingsForTests(settings);
  const unwatch = watchWebPush(() => {});
  using _ua = vi.spyOn(navigator, "userAgent", "get").mockReturnValue("iPad");
  using _permission = stubGlobal("Notification", { permission: "default" });
  const original = window.fetch.bind(window);
  const status = vi.fn(() =>
    Response.json({
      active: false,
      ready: true,
      revision: "1",
      environmentId: "env",
      publicKey: "key",
    }),
  );
  using _fetch = vi
    .spyOn(window, "fetch")
    .mockImplementation(async (url, init) =>
      url === "/_t3-push/status" ? status() : original(url, init),
    );
  const worker = new EventTarget();
  using _worker = vi
    .spyOn(navigator, "serviceWorker", "get")
    .mockReturnValue(worker as ServiceWorkerContainer);
  using _visible = vi.spyOn(document, "visibilityState", "get").mockReturnValue("visible");
  const navigate = vi.fn();
  const forget = vi.fn();
  const prior = useGuideRunStore.getState();
  using _restore = {
    [Symbol.dispose]() {
      unwatch();
      __setClientSettingsForTests(settings);
      useGuideRunStore.setState(prior);
    },
  };
  const click = () =>
    worker.dispatchEvent(
      Object.assign(new Event("message"), {
        origin: location.origin,
        source: { scriptURL: new URL("/notification-sw.js", location.origin).href },
        ports: [],
        data: {
          type: "t3-open",
          tag: "guide",
          id: "id",
          href: "/pull-requests?number=3#t3-guide=env%3Apr",
        },
      }),
    );
  const resume = () => {
    for (const name of ["pageshow", "online", "focus"]) window.dispatchEvent(new Event(name));
    document.dispatchEvent(new Event("visibilitychange"));
  };
  const stop = startWebNotificationBridge({ navigate } as unknown as AnyRouter, forget);
  try {
    resume();
    // The four restore signals share one in-flight check.
    expect(status).toHaveBeenCalledOnce();
    await refreshWebPush();
    _visible.mockReturnValue("hidden");
    document.dispatchEvent(new Event("visibilitychange"));
    click();
    expect(useGuideRunStore.getState().pageDetailTabs["env:pr"]).toBe("guide");
    expect(navigate).toHaveBeenCalledWith({ href: "/pull-requests?number=3" });
    expect(forget).toHaveBeenCalledWith("guide", "id");
  } finally {
    stop();
  }
  _visible.mockReturnValue("visible");
  resume();
  click();
  expect(status).toHaveBeenCalledOnce();
  expect(navigate).toHaveBeenCalledOnce();
});
