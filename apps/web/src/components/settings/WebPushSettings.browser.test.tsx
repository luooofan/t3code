import { expect, it, vi } from "vite-plus/test";
import { userEvent } from "vite-plus/test/browser";
import "~/index.css";

import { render, stubGlobal } from "../../../test/render";
import { __setClientSettingsForTests, getClientSettings } from "../../hooks/useSettings";
import { WebPushSettings } from "./WebPushSettings";
import { SettingsScopeProvider } from "./SettingsScopeContext";

it("subscribes on the tap, distinguishes a rejected test and revokes the local and remote subscription", async () => {
  const prior = getClientSettings();
  using _restore = {
    [Symbol.dispose]() {
      __setClientSettingsForTests(prior);
      localStorage.removeItem("t3code:web-push:v1");
    },
  };
  __setClientSettingsForTests({ ...prior, notificationMode: "notifications" });
  using _permission = stubGlobal("Notification", { permission: "granted" });
  const unsubscribe = vi.fn(async () => true);
  const subscription = { unsubscribe, toJSON: () => ({ endpoint: "example" }) };
  const subscribe = vi.fn(async () => {
    expect(navigator.userActivation.isActive).toBe(true);
    return subscription;
  });
  const getSubscription = vi
    .fn(async (): Promise<typeof subscription | null> => subscription)
    .mockResolvedValueOnce(null);
  const registration = {
    active: { state: "activated" },
    showNotification: vi.fn(),
    pushManager: { subscribe, getSubscription },
  };
  using _serviceWorker = vi.spyOn(navigator, "serviceWorker", "get").mockReturnValue({
    register: async () => registration,
  } as unknown as ServiceWorkerContainer);
  const calls: string[] = [];
  const original = window.fetch.bind(window);
  using _fetch = vi.spyOn(window, "fetch").mockImplementation(async (url, init) => {
    if (typeof url !== "string" || !url.startsWith("/_t3-push/")) return original(url, init);
    calls.push(url);
    if (url.endsWith("/status"))
      return Response.json({
        ready: true,
        active: false,
        environmentId: "env",
        publicKey: btoa("key"),
      });
    if (url.endsWith("/subscribe")) {
      expect(JSON.parse(String(init?.body))).toMatchObject({ sound: false, environmentId: "env" });
      return Response.json({ active: true });
    }
    if (url.endsWith("/test")) return new Response(null, { status: 502 });
    return Response.json({ active: false });
  });
  await using screen = await render(
    <SettingsScopeProvider search={{}} onChange={() => {}}>
      <WebPushSettings />
    </SettingsScopeProvider>,
  );
  const button = (name: string) => screen.getByRole("button", { name });
  await userEvent.click(button("Enable Web Push"));
  expect(subscribe).toHaveBeenCalledWith(expect.objectContaining({ userVisibleOnly: true }));
  await userEvent.click(button("Test Web Push"));
  await expect
    .element(screen.getByRole("status"))
    .toHaveTextContent("Web Push failed. Check permissions and the Mac service, then retry.");
  await userEvent.click(button("Disable Web Push"));
  await expect.element(button("Enable Web Push")).toBeInTheDocument();
  expect(unsubscribe).toHaveBeenCalledOnce();
  expect(calls).toContain("/_t3-push/unsubscribe");
  expect(registration.showNotification).not.toHaveBeenCalled();
});
