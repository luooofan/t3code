import type { OrchestrationV2ThreadShell } from "@t3tools/contracts/orchestrationV2";
import { presentUnlessPushed } from "../../webNotificationBridge";
import { expect, it, vi } from "vite-plus/test";
import { userEvent } from "vite-plus/test/browser";
import "~/index.css";

import { render, stubGlobal } from "../../../test/render";
import {
  __resetClientSettingsPersistenceForTests,
  __setClientSettingsForTests,
  getClientSettings,
} from "../../hooks/useSettings";
import { refreshWebPush, webPushSnapshot, stopWebPushForMode } from "../../webPush";
import { WebPushSettings } from "./WebPushSettings";
import { SettingsScopeProvider } from "./SettingsScopeContext";

it("preserves subscriptions across uncertain checks and fences late reads across user actions", async () => {
  const prior = getClientSettings();
  const marker = "t3code:web-push:v1";
  using _restore = {
    [Symbol.dispose]() {
      __setClientSettingsForTests(prior);
      localStorage.removeItem(marker);
      localStorage.removeItem(marker + ":revision");
    },
  };
  const settings = { ...prior, notificationMode: "notifications" as const };
  __setClientSettingsForTests(settings);
  using _ua = vi.spyOn(navigator, "userAgent", "get").mockReturnValue("iPad");
  const permission = { permission: "granted" };
  using _permission = stubGlobal("Notification", permission);
  let active = true;
  let revision = 1;
  let local = true;
  let match = true;
  let rejectUpload = false;
  let offline = false;
  const unsubscribe = vi.fn(async () => {
    local = false;
    return true;
  });
  const subscription = { unsubscribe, toJSON: () => ({ endpoint: "example" }) };
  const subscribe = vi.fn(async () => {
    expect(navigator.userActivation.isActive).toBe(true);
    local = true;
    return subscription;
  });
  const getSubscription = vi.fn(async (): Promise<typeof subscription | null> =>
    local ? subscription : null,
  );
  // Same script and scope, but the first active worker predates push support.
  let workerVersion = 1;
  const update = vi.fn(async () => {
    workerVersion = 2;
  });
  const registration = {
    update,
    scope: location.origin + "/__t3-notifications__/",
    active: {
      state: "activated",
      postMessage: (data: string, ports: MessagePort[]) => {
        expect(data).toBe("t3-push-version");
        ports[0]?.postMessage(workerVersion);
      },
    },
    showNotification: vi.fn(),
    pushManager: { subscribe, getSubscription },
  };
  using _serviceWorker = vi.spyOn(navigator, "serviceWorker", "get").mockReturnValue({
    register: async () => registration,
  } as unknown as ServiceWorkerContainer);
  const calls: string[] = [];
  const original = window.fetch.bind(window);
  let hold: (() => Promise<void>) | undefined;
  const testId = "ed0dc1eb-86d1-4b14-b851-c12d73c3ef61";
  let testStatus = 201;
  using _fetch = vi.spyOn(window, "fetch").mockImplementation(async (url, init) => {
    if (typeof url !== "string" || !url.startsWith("/_t3-push/")) return original(url, init);
    const action = url.split("/").at(-1)!;
    calls.push(action);
    const body = JSON.parse(String(init?.body));
    if (action === "status") {
      const status = {
        ready: true,
        active,
        matches: match && !!body.subscription,
        revision: String(revision),
        environmentId: "env",
        publicKey: btoa("key"),
      };
      if (hold) await hold();
      return Response.json(status);
    }
    if (action === "route") {
      expect(body.key).toBe(JSON.stringify(["thread", "completed", "run"]));
      return Response.json({ local: body.focused });
    }
    expect(body.revision).toBe(String(revision));
    if (action === "subscribe") {
      if (rejectUpload) return new Response(null, { status: 503 });
      expect(body).toMatchObject({ sound: false, environmentId: "env" });
      active = true;
      return Response.json({ active, revision: String(++revision) });
    }
    if (action === "unsubscribe") {
      if (offline) throw new TypeError("offline");
      active = false;
      return Response.json({ active, revision: String(++revision) });
    }
    if (action === "test" && testStatus === 400)
      return Response.json(
        {
          accepted: false,
          outcome: {
            id: "ced63943-5277-4675-8c77-54ac61d21da3",
            kind: "test",
            at: Date.now(),
            status: 400,
            reason: "BadWebPushTopic",
          },
        },
        { status: 502 },
      );
    if (action === "test")
      return testStatus === 201
        ? Response.json({
            accepted: true,
            outcome: { id: testId, status: 201, kind: "test", at: Date.now() },
          })
        : new Response(null, { status: testStatus });
    return Response.json({ active });
  });
  localStorage.setItem(marker, "env");
  await using screen = await render(
    <SettingsScopeProvider search={{}} onChange={() => {}}>
      <WebPushSettings />
    </SettingsScopeProvider>,
  );
  const button = (name: string) => screen.getByRole("button", { name });
  await expect.element(button("Test Web Push")).toBeInTheDocument();
  expect(webPushSnapshot().state).toBe("enabled");
  const present = vi.fn();
  const thread = {
    id: "thread",
    latestRunId: "run",
    status: "completed",
  } as OrchestrationV2ThreadShell;
  using focus = vi.spyOn(document, "hasFocus").mockReturnValue(false);
  using _visible = vi.spyOn(document, "visibilityState", "get").mockReturnValue("visible");
  void presentUnlessPushed("other", thread, present);
  expect(present).toHaveBeenCalledOnce();
  await presentUnlessPushed("env", thread, present);
  expect(present).toHaveBeenCalledOnce();
  focus.mockReturnValue(true);
  await presentUnlessPushed("env", thread, present);
  expect(present).toHaveBeenCalledTimes(2);
  expect(calls.filter((action) => action === "route")).toHaveLength(2);
  expect(update).toHaveBeenCalledOnce();
  expect(update.mock.invocationCallOrder[0]).toBeLessThan(
    getSubscription.mock.invocationCallOrder[0]!,
  );
  const check = async (state: string) => {
    await refreshWebPush();
    expect(webPushSnapshot().state).toBe(state);
    expect(localStorage.getItem(marker)).toBe("env");
    expect(unsubscribe).not.toHaveBeenCalled();
    expect(calls).not.toContain("unsubscribe");
  };
  getSubscription.mockResolvedValueOnce(null);
  await check("missing");
  getSubscription.mockRejectedValueOnce(new Error("unavailable"));
  await check("unreadable");
  permission.permission = "default";
  await check("permission");
  await expect.element(screen.getByText(/Permission is uncertain/)).toBeInTheDocument();
  permission.permission = "granted";
  __resetClientSettingsPersistenceForTests();
  const count = calls.length;
  await refreshWebPush();
  expect(calls).toHaveLength(count);
  __setClientSettingsForTests({ ...settings, notificationMode: "off" });
  await check("enabled");
  __setClientSettingsForTests(settings);
  match = false;
  await check("mismatch");
  match = true;
  active = false;
  await check("unlinked");
  rejectUpload = true;
  await userEvent.click(button("Reconnect"));
  await expect.element(screen.getByText(/HTTP 503/)).toBeInTheDocument();
  expect(unsubscribe).not.toHaveBeenCalled();
  rejectUpload = false;
  active = true;
  await check("enabled");
  expect(calls).toContain("preferences");
  await userEvent.click(button("Test Web Push"));
  await expect.element(screen.getByText(/Worker receipt unknown/)).toBeInTheDocument();
  expect(registration.showNotification).not.toHaveBeenCalled();
  testStatus = 400;
  await userEvent.click(button("Test Web Push"));
  await expect
    .element(screen.getByText(/#ced63943 .*HTTP\s400 .*BadWebPushTopic/))
    .toBeInTheDocument();
  await expect.element(screen.getByText(/Your subscription is still active/)).toBeInTheDocument();
  await expect
    .element(
      screen.getByText(
        /Worker receipt unknown|accepted the request|Check permissions|Check your pairing/,
      ),
    )
    .not.toBeInTheDocument();
  await expect.element(button("Test Web Push")).toBeEnabled();
  expect(webPushSnapshot().remote).toMatchObject({ active: true, matches: true, revision: "1" });
  expect(unsubscribe).not.toHaveBeenCalled();
  expect(calls).not.toContain("unsubscribe");
  testStatus = 401;
  await userEvent.click(button("Test Web Push"));
  await expect.element(screen.getByText(/Check your pairing.*HTTP 401/)).toBeInTheDocument();
  await expect.element(screen.getByText(/Enabled on this device and Mac/)).not.toBeInTheDocument();
  testStatus = 502;
  await userEvent.click(button("Test Web Push"));
  await expect
    .element(screen.getByText(/Check the Web Push service.*HTTP 502/))
    .toBeInTheDocument();

  const started = Promise.withResolvers<void>();
  const released = Promise.withResolvers<void>();
  hold = () => {
    hold = undefined;
    started.resolve();
    return released.promise;
  };
  const stale = refreshWebPush();
  await started.promise;
  await userEvent.click(button("Disable Web Push"));
  await expect.element(button("Enable Web Push")).toBeInTheDocument();
  expect(unsubscribe).toHaveBeenCalledOnce();
  await userEvent.click(button("Enable Web Push"));
  await expect.element(button("Test Web Push")).toBeInTheDocument();
  expect(subscribe).toHaveBeenCalledWith(expect.objectContaining({ userVisibleOnly: true }));
  released.resolve();
  await stale;
  expect(webPushSnapshot().remote?.revision).toBe("3");
  expect(localStorage.getItem(marker)).toBe("env");

  permission.permission = "denied";
  await refreshWebPush();
  expect(active).toBe(false);
  expect(webPushSnapshot().state).toBe("denied");
  await expect.element(screen.getByText(/Notifications blocked/)).toBeInTheDocument();
  permission.permission = "granted";
  await refreshWebPush();
  expect(webPushSnapshot().state).toBe("unlinked");
  expect(active).toBe(false);
  await userEvent.click(button("Reconnect"));
  await expect.element(button("Test Web Push")).toBeInTheDocument();
  stopWebPushForMode();
  await expect.element(button("Enable Web Push")).toBeInTheDocument();
  expect(active).toBe(false);
  expect(localStorage.getItem(marker)).toBeNull();

  await userEvent.click(button("Enable Web Push"));
  await expect.element(button("Test Web Push")).toBeInTheDocument();
  offline = true;
  await userEvent.click(button("Disable Web Push"));
  await expect.element(screen.getByText(/Turn-off not confirmed/)).toBeInTheDocument();
  expect(local).toBe(false);
  expect(localStorage.getItem(marker)).toBe("remove:env");
  offline = false;
  revision++;
  local = true;
  const beforeRetry = calls.filter((action) => action === "unsubscribe").length;
  await refreshWebPush();
  expect(calls.filter((action) => action === "unsubscribe")).toHaveLength(beforeRetry);
  expect(active).toBe(true);
  expect(local).toBe(true);
  expect(webPushSnapshot().state).toBe("stopping");
});
