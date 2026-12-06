(async () => {
  const status = document.getElementById("linktext");
  const log = document.getElementById("log");
  const statusMessage = (text) => {
    status.textContent = text;
    log.textContent = text;
  };
  status.setAttribute("role", "status");
  statusMessage("Loading virtual ECU…");
  document.body.inert = true;
  let worker;
  try {
    if (!navigator.serviceWorker || !window.WebAssembly) {
      throw new Error(
        "Open this page over HTTPS in a browser that supports WebAssembly and service workers.",
      );
    }
    await navigator.serviceWorker.register("service.js");
    await navigator.serviceWorker.ready;
    if (!navigator.serviceWorker.controller) {
      await new Promise((resolve) =>
        navigator.serviceWorker.addEventListener("controllerchange", resolve, {
          once: true,
        }),
      );
    }
    const token = await new Promise((resolve) => {
      const channel = new MessageChannel();
      channel.port1.onmessage = ({ data }) => {
        channel.port1.close();
        resolve(data);
      };
      navigator.serviceWorker.controller.postMessage("client-id", [
        channel.port2,
      ]);
    });
    document.querySelector('meta[name="yf-token"]').content = token;
    worker = new Worker("worker.js");
    await new Promise((resolve, reject) => {
      worker.onmessage = ({ data }) =>
        data === "ready" ? resolve() : reject(new Error(data.error));
      worker.onerror = (event) => reject(new Error(event.message));
      worker.postMessage({ start: token });
    });
    navigator.serviceWorker.addEventListener("message", ({ data, ports }) => {
      if (ports[0])
        worker.postMessage(
          data,
          data.body ? [ports[0], data.body.buffer] : [ports[0]],
        );
    });
    worker.onmessage = () =>
      statusMessage("Virtual ECU stopped. Reload to restart.");
    worker.onerror = () =>
      statusMessage("Virtual ECU stopped. Reload to restart.");
    // Native download navigations can lose their requesting tab in Safari
    // and Chromium. Fetch through this tab, then save the resulting Blob.
    document.addEventListener(
      "click",
      async (event) => {
        const link = event.target.closest("a[download]");
        if (!link) return;
        const url = new URL(link.href);
        if (url.origin !== location.origin || !url.pathname.startsWith("/api/"))
          return;
        event.preventDefault();
        try {
          const response = await fetch(url);
          if (!response.ok)
            throw new Error("Download failed (" + response.status + ")");
          const save = document.createElement("a");
          const name = /filename="?([^";]+)/i.exec(
            response.headers.get("Content-Disposition") || "",
          );
          save.download = link.download || name?.[1] || "yotaflash-download";
          save.href = URL.createObjectURL(await response.blob());
          document.body.append(save);
          save.click();
          save.remove();
          setTimeout(() => URL.revokeObjectURL(save.href), 60000);
        } catch (error) {
          log.textContent += "\n" + error.message;
        }
      },
      true,
    );
    log.textContent = "";
    for (const source of document.querySelectorAll("script[data-app-src]")) {
      await new Promise((resolve, reject) => {
        const script = document.createElement("script");
        script.src = source.dataset.appSrc;
        script.onload = resolve;
        script.onerror = () =>
          reject(new Error("Could not load the YotaFlash interface."));
        document.body.append(script);
      });
    }
  } catch (error) {
    worker?.terminate();
    statusMessage("Could not start the demo. Reload to retry.");
    log.textContent += " " + error.message;
  } finally {
    document.body.inert = false;
  }
})();
