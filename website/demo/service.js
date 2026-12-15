// Keep the shared application's HTTP, download and EventSource semantics on
// static hosting. Each tab owns its Go worker and its own virtual vehicle.
self.addEventListener("install", (event) =>
  event.waitUntil(self.skipWaiting()),
);
self.addEventListener("activate", (event) =>
  event.waitUntil(self.clients.claim()),
);
self.addEventListener("message", (event) => {
  if (event.data === "client-id") event.ports[0].postMessage(event.source.id);
});

const scope = new URL(self.registration.scope);
self.addEventListener("fetch", (event) => {
  const url = new URL(event.request.url);
  if (url.origin !== scope.origin) return;
  // The unchanged desktop client uses root-relative API and asset URLs.
  if (url.pathname.startsWith("/static/")) {
    event.respondWith(
      Response.redirect(new URL("." + url.pathname + url.search, scope)),
    );
  } else if (url.pathname.startsWith("/api/")) {
    event.respondWith(dispatch(event, url));
  }
});

async function dispatch(event, url) {
  const request = event.request;
  const client = event.clientId && (await self.clients.get(event.clientId));
  if (!client || !client.url.startsWith(scope.href)) {
    return Response.json(
      { error: "Reopen the demo to start a virtual ECU." },
      { status: 409 },
    );
  }
  const body =
    request.method === "POST"
      ? new Uint8Array(await request.arrayBuffer())
      : null;
  const channel = new MessageChannel();
  const port = channel.port1;
  let controller;
  const cancel = () => {
    port.postMessage("cancel");
    port.close();
  };
  const stream = new ReadableStream({
    start(value) {
      controller = value;
    },
    cancel,
  });
  const response = new Promise((resolve, reject) => {
    const timer = setTimeout(() => {
      cancel();
      reject(new Error("Virtual ECU did not respond"));
    }, 90000);
    port.onmessage = ({ data }) => {
      if (data.status) {
        clearTimeout(timer);
        resolve(
          new Response(
            data.status === 204 || data.status === 304 ? null : stream,
            data,
          ),
        );
      } else if (data === "end") {
        controller.close();
        port.close();
      } else {
        controller.enqueue(data);
      }
    };
  });
  client.postMessage(
    {
      path: url.pathname + url.search,
      method: request.method,
      contentType: request.headers.get("Content-Type") || "",
      token: request.headers.get("X-YF-Token") || "",
      body,
    },
    body ? [channel.port2, body.buffer] : [channel.port2],
  );
  return response;
}
