const byId = (id) => document.getElementById(id);
const statusLine = byId("status");
const buttons = document.querySelectorAll("[data-action]");
const download = byId("download");
const descriptions = {
  P0113: "Intake air temperature sensor circuit high",
  P0500: "Vehicle speed sensor",
};
const pending = {
  identify: "Reading vehicle identity…",
  scan: "Scanning for trouble codes…",
  clear: "Clearing codes and checking the controller…",
  read: "Reading virtual flash memory…",
};
let worker;
let hasFaults = false;

function setAvailable(available) {
  for (const button of buttons) {
    button.disabled =
      !available || (button.dataset.action === "clear" && !hasFaults);
  }
}

function setStatus(message, state) {
  statusLine.textContent = message;
  statusLine.dataset.state = state;
}

function showFaults(codes) {
  const list = document.createElement("ul");
  for (const code of codes) {
    const row = document.createElement("li");
    const label = document.createElement("b");
    label.textContent = code;
    row.append(
      label,
      document.createTextNode(descriptions[code] || "Diagnostic trouble code"),
    );
    list.append(row);
  }
  byId("faults").replaceChildren(
    codes.length ? list : "No trouble codes stored.",
  );
  hasFaults = codes.length > 0;
}

function offline(message) {
  worker?.terminate();
  setAvailable(false);
  setStatus(message + " Choose Restart demo to try again.", "error");
}

function receive({ data }) {
  switch (data.type) {
    case "ready":
      setStatus("Virtual adapter connected", "ready");
      break;
    case "identify":
      for (const key of ["vin", "calibration", "cvn", "vehicle"])
        byId(key).textContent = data[key];
      setStatus("Vehicle identity received", "ready");
      break;
    case "scan":
    case "clear":
      showFaults(data.codes);
      setStatus(
        data.type === "clear"
          ? "Codes cleared and rescanned"
          : "Trouble code scan complete",
        "ready",
      );
      break;
    case "progress":
      byId("progress").value = data.percent;
      return;
    case "read":
      if (download.hasAttribute("href")) URL.revokeObjectURL(download.href);
      download.href = URL.createObjectURL(
        new Blob([data.image], { type: "application/octet-stream" }),
      );
      download.hidden = false;
      byId("progress").value = 100;
      byId("read-result").textContent =
        data.image.byteLength.toLocaleString() +
        " bytes read · SHA-256 " +
        data.digest;
      setStatus("Virtual flash read complete", "ready");
      break;
    case "offline":
      offline(data.message);
      return;
    case "error":
      setStatus(data.message, "error");
      break;
    default:
      return;
  }
  setAvailable(true);
}

for (const button of buttons) {
  button.addEventListener("click", () => {
    setAvailable(false);
    const action = button.dataset.action;
    setStatus(pending[action], "busy");
    if (action === "read") {
      byId("progress").value = 0;
      byId("read-result").textContent = "Reading the simulated controller…";
      download.hidden = true;
    }
    worker.postMessage(action);
  });
}

byId("restart").addEventListener("click", () => location.reload());
try {
  worker = new Worker("worker.js");
  worker.onmessage = receive;
  worker.onerror = () =>
    offline("The browser could not start the virtual ECU.");
} catch {
  offline("This demo needs a browser with WebAssembly and web workers.");
}
