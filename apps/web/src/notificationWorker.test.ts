// oxlint-disable effecttsgo/node-builtin-import -- run the exact public worker in an isolated worker global.
import * as NodeFS from "node:fs";
import * as NodeVM from "node:vm";
import { expect, it, vi } from "vite-plus/test";

it("routes only same-origin notifications, reuses the editor and opens a deep link if closed", async () => {
  const origin = "https://app.test";
  const openWindow = vi.fn();
  const focus = vi.fn(async () => {});
  const postMessage = vi.fn((_message: unknown, ports: MessagePort[]) =>
    ports[0]?.postMessage(true),
  );
  const windows = [{ url: origin, frameType: "top-level", focus, postMessage }];
  const worker = Object.assign(new EventTarget(), {
    location: new URL(origin),
    clients: { matchAll: async () => windows, openWindow },
  });
  NodeVM.runInNewContext(
    NodeFS.readFileSync(new URL("../public/notification-sw.js", import.meta.url), "utf8"),
    {
      self: worker,
      URL,
      MessageChannel,
      setTimeout,
      clearTimeout,
    },
  );
  const click = async (href: string) => {
    const notification = { tag: "thread", data: { id: "new", href }, close: vi.fn() };
    const waitUntil = vi.fn<(_: Promise<void>) => void>();
    worker.dispatchEvent(
      Object.assign(new Event("notificationclick"), { notification, waitUntil }),
    );
    await waitUntil.mock.calls[0]![0];
  };
  await click("//other.test/path");
  expect(postMessage).not.toHaveBeenCalled();
  expect(openWindow).not.toHaveBeenCalled();
  await click("/env/thread");
  expect(focus).toHaveBeenCalledOnce();
  expect(postMessage.mock.calls[0]![0]).toMatchObject({
    type: "t3-open",
    href: origin + "/env/thread",
    id: "new",
  });
  expect(openWindow).not.toHaveBeenCalled();
  windows.length = 0;
  const guide = "/pull-requests?repository=a%2Fb&number=42#t3-guide=run";
  await click(guide);
  expect(openWindow).toHaveBeenCalledExactlyOnceWith(origin + guide);
});

it("shows a remote push without a live window, using generic localized labels and encoded paths", async () => {
  const showNotification = vi.fn(async (_title: string, _options: NotificationOptions) => {});
  const worker = Object.assign(new EventTarget(), { registration: { showNotification } });
  NodeVM.runInNewContext(
    NodeFS.readFileSync(new URL("../public/notification-sw.js", import.meta.url), "utf8"),
    { self: worker, crypto },
  );
  const push = async (payload: object) => {
    const waitUntil = vi.fn<(_: Promise<void>) => void>();
    worker.dispatchEvent(
      Object.assign(new Event("push"), { data: { json: () => payload }, waitUntil }),
    );
    await waitUntil.mock.calls[0]![0];
  };
  const id = "ed0dc1eb-86d1-4b14-b851-c12d73c3ef61";
  await push({
    kind: "approval",
    locale: "zh-CN",
    silent: false,
    id,
    tag: "same",
    environmentId: "a/b",
    threadId: "t:42",
    href: "https://other.invalid",
    title: "secret",
  });
  expect(showNotification).toHaveBeenCalledExactlyOnceWith("T3 Code", {
    body: "需要批准",
    tag: "same",
    silent: false,
    data: { id, href: "/a%2Fb/t%3A42" },
  });
  await push({ kind: "test", locale: "zh", id });
  expect(showNotification).toHaveBeenLastCalledWith(
    "T3 Code · Web Push",
    expect.objectContaining({ body: "测试通知" }),
  );
  showNotification.mockRejectedValueOnce(new Error("display failed"));
  await expect(push({ kind: "test", id })).rejects.toThrow("display failed");
  await push({});
  expect(showNotification).toHaveBeenLastCalledWith(
    "T3 Code",
    expect.objectContaining({ silent: true, body: "T3 Code" }),
  );
});

it("acknowledges the active push version and displays even if receipt storage is blocked", async () => {
  const showNotification = vi.fn(async () => {});
  const worker = Object.assign(new EventTarget(), { registration: { showNotification } });
  Object.defineProperty(worker, "indexedDB", {
    get() {
      throw new Error("blocked");
    },
  });
  NodeVM.runInNewContext(
    NodeFS.readFileSync(new URL("../public/notification-sw.js", import.meta.url), "utf8"),
    { self: worker, crypto },
  );
  const postMessage = vi.fn();
  worker.dispatchEvent(
    Object.assign(new Event("message"), { data: "t3-push-version", ports: [{ postMessage }] }),
  );
  expect(postMessage).toHaveBeenCalledExactlyOnceWith(2);
  const waitUntil = vi.fn<(_: Promise<void>) => void>();
  worker.dispatchEvent(Object.assign(new Event("push"), { waitUntil }));
  expect(showNotification).toHaveBeenCalledOnce();
  await waitUntil.mock.calls[0]![0];
});
