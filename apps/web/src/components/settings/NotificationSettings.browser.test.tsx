import { mSource } from "gt-react";
import { expect, it, vi } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser";

import "~/index.css";
import { render, stubGlobal } from "../../../test/render";
import { enableSystemNotifications } from "../../systemNotifications";
import { NotificationSettings } from "./NotificationSettings";
import { SettingsScopeProvider } from "./SettingsScopeContext";

it("requests permission in the selection gesture and reports a failed test separately", async () => {
  using _push = stubGlobal("PushManager", undefined);
  using _platform = vi.spyOn(navigator, "platform", "get").mockReturnValue("MacIntel");
  using _ua = vi
    .spyOn(navigator, "userAgent", "get")
    .mockReturnValue("Mozilla/5.0 (Macintosh) Version/17 Safari");
  using _touch = vi.spyOn(navigator, "maxTouchPoints", "get").mockReturnValue(5);
  using _standalone = vi.spyOn(window, "matchMedia").mockImplementation(
    (query) =>
      ({
        matches: query === "(display-mode: standalone)",
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
      }) as unknown as MediaQueryList,
  );
  const requestPermission = vi.fn(async () => {
    expect(navigator.userActivation.isActive).toBe(true);
    NotificationStub.permission = "granted";
    return "granted";
  });
  const NotificationStub = { permission: "default", requestPermission };
  using _notification = stubGlobal("Notification", NotificationStub);
  const showNotification = vi
    .fn()
    .mockRejectedValueOnce(new TypeError("display"))
    .mockResolvedValue(undefined);
  const register = vi.fn(async () => ({ active: { state: "activated" }, showNotification }));
  using _serviceWorker = vi
    .spyOn(navigator, "serviceWorker", "get")
    .mockReturnValue({ register } as unknown as ServiceWorkerContainer);
  await using screen = await render(
    <SettingsScopeProvider search={{}} onChange={() => {}}>
      <NotificationSettings />
    </SettingsScopeProvider>,
  );
  const trigger = screen.getByRole("combobox", { name: "Thread notifications" });
  const choose = async (name: string) => {
    await userEvent.click(trigger);
    await userEvent.click(page.getByRole("option", { name }));
  };
  NotificationStub.permission = "denied";
  await choose("Notifications only");
  await expect
    .element(screen.getByRole("status"))
    .toHaveTextContent(
      "Allow notifications in your browser or system settings, then choose this option again. Sound only is still available.",
    );
  await expect.element(trigger).toHaveTextContent("Off");
  expect(register).not.toHaveBeenCalled();
  NotificationStub.permission = "default";
  register.mockRejectedValueOnce(new Error("registration"));
  await choose("Notifications only");
  await expect
    .element(screen.getByRole("status"))
    .toHaveTextContent(
      "Could not start the notification service. Reload T3 Code over HTTPS and try again. Sound only is still available.",
    );
  await expect.element(trigger).toHaveTextContent("Off");
  await choose("Notifications only");
  expect(requestPermission).toHaveBeenCalledOnce();
  await expect.element(trigger).toHaveTextContent("Notifications only");
  const test = screen.getByRole("button", { name: "Test notification" });
  await userEvent.click(test);
  await expect
    .element(screen.getByRole("status"))
    .toHaveTextContent(
      "The system could not show the notification. Check notification settings and try again.",
    );
  await userEvent.click(test);
  await expect.element(screen.getByRole("status")).not.toBeInTheDocument();
  expect(showNotification).toHaveBeenCalledTimes(2);
  expect(showNotification).toHaveBeenLastCalledWith(
    "T3 Code",
    expect.objectContaining({ silent: true }),
  );
  await choose("Sound only");
  await expect.element(test).not.toBeInTheDocument();
  expect(requestPermission).toHaveBeenCalledOnce();
});

it("explains the Home Screen requirement before checking APIs, and separates prompt errors", async () => {
  using _ua = vi.spyOn(navigator, "userAgent", "get").mockReturnValue("iPad");
  using _notification = stubGlobal("Notification", undefined);
  expect(await enableSystemNotifications(mSource)).toContain("Home Screen");
  using _standalone = vi
    .spyOn(window, "matchMedia")
    .mockReturnValue({ matches: true } as MediaQueryList);
  expect(await enableSystemNotifications(mSource)).toContain("supported browser");
  const requestPermission = vi.fn().mockRejectedValue(new Error("prompt failed"));
  using _api = stubGlobal("Notification", { permission: "default", requestPermission });
  const result = enableSystemNotifications(mSource);
  expect(requestPermission).toHaveBeenCalledOnce();
  expect(await result).toContain("Could not request");
});
