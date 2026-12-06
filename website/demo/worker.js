async function start(token) {
  importScripts("wasmfs.js", "wasm_exec.js");
  self.fs = new WasmFs.WasmFs().fs;
  self.fs.mkdirSync("/tmp");
  const go = new Go();
  go.env = {
    PWD: "/",
    TMPDIR: "/tmp",
    YOTAFLASH_STATE_DIR: "/yotaflash",
    YOTAFLASH_DEMO_TOKEN: token,
  };
  const compressed = typeof DecompressionStream === "function";
  let response = await fetch(
    compressed ? "yotaflash.wasm.gz" : "yotaflash.wasm",
  );
  if (!response.ok) throw new Error("Could not download YotaFlash.");
  if (compressed) {
    response = new Response(
      response.body.pipeThrough(new DecompressionStream("gzip")),
      {
        headers: { "Content-Type": "application/wasm" },
      },
    );
  }
  const { instance } = await WebAssembly.instantiateStreaming(
    response,
    go.importObject,
  );
  await go.run(instance);
  throw new Error("The virtual ECU stopped.");
}

self.onmessage = ({ data, ports }) => {
  if (data.start) {
    start(data.start).catch((error) =>
      self.postMessage({ error: error.message }),
    );
  } else {
    self.serveDemo(data, ports[0]);
  }
};
