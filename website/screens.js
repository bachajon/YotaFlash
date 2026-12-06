const viewer = document.querySelector("#viewer");
const image = viewer.querySelector("img");
const title = viewer.querySelector("h2");
const original = viewer.querySelector(".original");
const close = viewer.querySelector("button");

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
