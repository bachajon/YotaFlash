// The Go program takes over onmessage after constructing the virtual controller.
async function start() {
  importScripts("wasm_exec.js");
  const go = new Go();
  const response = await fetch("yotaflash.wasm");
  if (!response.ok) throw new Error("The virtual ECU could not be downloaded.");
  const { instance } = await WebAssembly.instantiate(
    await response.arrayBuffer(),
    go.importObject,
  );
  await go.run(instance);
  throw new Error("The virtual ECU stopped.");
}

start().catch((error) =>
  self.postMessage({ type: "offline", message: error.message }),
);
