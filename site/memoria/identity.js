/* Memoria sleeping lake wake interaction. No theme toggle, no storage, no network calls. */
(function () {
  "use strict";
  var host = document.querySelector('[data-cid-mount="memoria"]');
  if (!host) return;
  var stage = document.getElementById("lake-stage");
  var btn = document.getElementById("wake-btn");
  var reply = document.getElementById("lake-reply");
  var awake = false;

  function setAwake(next) {
    awake = Boolean(next);
    host.dataset.awake = String(awake);
    if (btn) {
      btn.textContent = awake ? "Let the water settle" : "Wake the water";
      btn.setAttribute("aria-pressed", String(awake));
    }
    if (reply) {
      reply.textContent = awake
        ? "Something looks slow, and it has looked like this before. You may want to take a look."
        : "The water is still. Nothing looks slow.";
    }
    host.dispatchEvent(new CustomEvent("catena:identity-state", {
      bubbles: true,
      detail: { slug: "memoria", state: awake ? 1 : 0, reply: reply ? reply.textContent : "" }
    }));
  }

  function toggle() { setAwake(!awake); }
  if (stage) stage.addEventListener("click", toggle);
  if (btn) btn.addEventListener("click", toggle);
  host.dataset.cidMounted = "true";
  setAwake(false);
})();
