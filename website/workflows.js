const chapters = document.querySelector(".workflow-chapters");
const tabs = [...chapters.querySelectorAll("button")];
const panels = tabs.map(tab => document.getElementById(tab.getAttribute("aria-controls")));
const videos = panels.map(panel => panel.querySelector("video"));
const reducedMotion = matchMedia("(prefers-reduced-motion: reduce)");
const compactLayout = matchMedia("(max-width: 62rem)");
const phoneLayout = matchMedia("(max-width: 38rem)");
const previewed = new Set();
let selected = 0;
let inView = false;

function preview() {
  if (!inView || document.hidden || reducedMotion.matches || navigator.connection?.saveData) return;
  const video = videos[selected];
  if (previewed.has(video)) return;
  previewed.add(video);
  video.play().catch(() => {}); // Native controls remain available if autoplay is blocked.
}

function select(index, updateLink = false) {
  videos[selected].pause();
  selected = index;
  tabs.forEach((tab, i) => {
    tab.setAttribute("aria-selected", String(i === index));
    tab.tabIndex = i === index ? 0 : -1;
    panels[i].hidden = i !== index;
  });
  if (updateLink) history.replaceState(history.state, "", "#" + panels[index].id);
  preview();
}

chapters.setAttribute("role", "tablist");
function setOrientation() {
  chapters.setAttribute("aria-orientation", compactLayout.matches ? "horizontal" : "vertical");
}
setOrientation();
compactLayout.addEventListener("change", setOrientation);
tabs.forEach((tab, i) => {
  tab.setAttribute("role", "tab");
  panels[i].setAttribute("role", "tabpanel");
  panels[i].setAttribute("aria-labelledby", tab.id);
  const video = videos[i];
  const media = document.createElement("div");
  media.className = "workflow-media";
  video.before(media);
  const play = document.createElement("button");
  play.type = "button";
  play.className = "workflow-play";
  play.textContent = "Play recording";
  play.setAttribute("aria-label", "Play " + video.getAttribute("aria-label"));
  media.append(video, play);
  video.controls = false;
  play.addEventListener("click", () => {
    video.play().then(() => video.focus()).catch(() => {
      video.controls = true;
      play.hidden = true;
      video.focus();
    });
  });
  tab.addEventListener("click", () => { if (i !== selected) select(i, true); });
  tab.addEventListener("keydown", event => {
    const forward = compactLayout.matches ? "ArrowRight" : "ArrowDown";
    const back = compactLayout.matches ? "ArrowLeft" : "ArrowUp";
    const destinations = {
      [forward]: (i + 1) % tabs.length,
      [back]: (i + tabs.length - 1) % tabs.length,
      Home: 0,
      End: tabs.length - 1,
    };
    if (compactLayout.matches) {
      const columns = phoneLayout.matches ? 2 : 4;
      if (i + columns < tabs.length) destinations.ArrowDown = i + columns;
      if (i >= columns) destinations.ArrowUp = i - columns;
    }
    const next = destinations[event.key];
    if (next === undefined) return;
    event.preventDefault();
    tabs[next].focus();
    if (next !== selected) select(next, true);
  });
  video.addEventListener("playing", () => {
    video.controls = true;
    play.hidden = true;
    previewed.add(video);
  });
});
function openLinkedRecording() {
  const index = panels.findIndex(panel => location.hash === "#" + panel.id);
  if (index < 0) return false;
  select(index);
  return true;
}
if (!openLinkedRecording()) select(0);
chapters.hidden = false;
window.addEventListener("hashchange", openLinkedRecording);

if ("IntersectionObserver" in window) {
  new IntersectionObserver(([entry]) => {
    inView = entry.intersectionRatio >= 0.45;
    if (inView) preview();
    else videos[selected].pause();
  }, { threshold: [0, 0.45] }).observe(document.querySelector(".workflow-stage"));
}
document.addEventListener("visibilitychange", () => {
  if (document.hidden) videos[selected].pause();
  else preview();
});
reducedMotion.addEventListener("change", () => {
  if (reducedMotion.matches) videos[selected].pause();
  else preview();
});
