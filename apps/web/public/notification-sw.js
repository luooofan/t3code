// This worker only handles notifications already posted by an open page.
async function windows() {
  const clients = await self.clients.matchAll({ type: "window", includeUncontrolled: true });
  return clients.filter(
    (client) =>
      client.frameType !== "nested" && new URL(client.url).origin === self.location.origin,
  );
}

function deliver(client, data) {
  // A window can be reloading or serving another same-origin app. Only a T3
  // router acknowledges the message. Never navigate a live editor away.
  return new Promise((resolve) => {
    const { port1, port2 } = new MessageChannel();
    const finish = (accepted) => {
      clearTimeout(timer);
      port1.close();
      resolve(accepted);
    };
    const timer = setTimeout(() => finish(false), 1000);
    port1.onmessage = (event) => finish(event.data === true);
    client.postMessage(data, [port2]);
  });
}

async function openNotification(notification) {
  const { href, id } = notification.data ?? {};
  if (typeof href !== "string" || typeof id !== "string") return;
  let url;
  try {
    url = new URL(href, self.location.origin);
  } catch {
    return;
  }
  if (
    url.origin !== self.location.origin ||
    url.protocol !== self.location.protocol ||
    url.pathname.startsWith("//")
  )
    return;
  notification.close();
  for (const client of await windows()) {
    try {
      // A suspended page may only process its message once focused. Never open
      // a second window if the router accepted the click but focus was denied.
      const hidden = client.visibilityState === "hidden";
      if (hidden) await client.focus().catch(() => undefined);
      if (await deliver(client, { type: "t3-open", id, tag: notification.tag, href: url.href })) {
        if (!hidden) await client.focus().catch(() => undefined);
        return;
      }
    } catch {
      // The window may have closed since matchAll.
    }
  }
  await self.clients.openWindow(url.href);
}

self.addEventListener("notificationclick", (event) => {
  event.waitUntil(openNotification(event.notification));
});

self.addEventListener("notificationclose", (event) => {
  const { tag, data } = event.notification;
  event.waitUntil(
    windows().then((clients) => {
      for (const client of clients) client.postMessage({ type: "t3-close", tag, id: data?.id }, []);
    }),
  );
});
