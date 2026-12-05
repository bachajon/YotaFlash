const viewer = document.querySelector("#viewer");
const image = viewer.querySelector("img");
const title = viewer.querySelector("h2");
const original = viewer.querySelector(".original");
const close = viewer.querySelector("button");

const vehicleSlides = document.querySelector(".vehicle-slides");
const vehicles = [...vehicleSlides.querySelectorAll("figure")];
const vehicleControls = document.querySelector(".vehicle-controls");
const playback = vehicleControls.querySelector("[data-playback]");
const reducedMotion = window.matchMedia("(prefers-reduced-motion: reduce)");
let currentVehicle = 0;
let playing = !reducedMotion.matches;
let vehicleTimer;

function advanceVehicle(step) {
  vehicles[currentVehicle].hidden = true;
  currentVehicle = (currentVehicle + step + vehicles.length) % vehicles.length;
  vehicles[currentVehicle].hidden = false;
}

function updateVehiclePlayback() {
  window.clearInterval(vehicleTimer);
  playback.textContent = playing ? "Pause" : "Play";
  playback.setAttribute(
    "aria-label",
    playing ? "Pause slideshow" : "Play slideshow",
  );
  vehicleSlides.setAttribute("aria-live", playing ? "off" : "polite");
  if (playing && !document.hidden) {
    vehicleTimer = window.setInterval(() => advanceVehicle(1), 5000);
  }
}

function pauseVehicles() {
  playing = false;
  updateVehiclePlayback();
}

for (const [selector, step] of [
  ["[data-previous]", -1],
  ["[data-next]", 1],
]) {
  vehicleControls.querySelector(selector).addEventListener("click", () => {
    pauseVehicles();
    advanceVehicle(step);
  });
}
playback.addEventListener("click", () => {
  playing = !playing;
  updateVehiclePlayback();
});
vehicleSlides.addEventListener("focusin", pauseVehicles);
reducedMotion.addEventListener("change", () => {
  if (reducedMotion.matches) pauseVehicles();
});
document.addEventListener("visibilitychange", updateVehiclePlayback);
updateVehiclePlayback();
vehicleControls.hidden = false;

if (typeof viewer.showModal === "function") {
  for (const link of document.querySelectorAll(".screen")) {
    link.addEventListener("click", (event) => {
      if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey)
        return;
      event.preventDefault();
      image.src = link.href;
      image.alt = link.querySelector("img").alt;
      title.textContent = link
        .closest("article")
        .querySelector("h3").textContent;
      original.href = link.href;
      viewer.showModal();
      close.focus();
    });
  }
  close.addEventListener("click", () => viewer.close());
  viewer.addEventListener("click", (event) => {
    if (event.target !== viewer) return;
    const box = viewer.getBoundingClientRect();
    if (
      event.clientX < box.left ||
      event.clientX > box.right ||
      event.clientY < box.top ||
      event.clientY > box.bottom
    )
      viewer.close();
  });
}
