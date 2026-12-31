// Loud sounds without any sound files. A browser only allows sound after the
// first touch, so every touch wakes it.
let ctx, loop;
export const buzz = (how) => { if (navigator.userActivation?.hasBeenActive) navigator.vibrate?.(how); };
export function wake() { try { ctx ||= new AudioContext(); if (ctx.state === "suspended") ctx.resume(); } catch { /* no sound on this device */ } }
export const canSound = () => ctx?.state === "running";
addEventListener("pointerdown", wake, true);
addEventListener("keydown", wake, true);

function note(from, to, at, long, loud) {
  const o = ctx.createOscillator(), g = ctx.createGain();
  o.type = "square";
  o.frequency.setValueAtTime(from, at);
  o.frequency.linearRampToValueAtTime(to, at + long);
  g.gain.setValueAtTime(loud, at);
  g.gain.setValueAtTime(loud, at + long - 0.02);
  g.gain.linearRampToValueAtTime(0, at + long);
  o.connect(g).connect(ctx.destination);
  o.start(at);
  o.stop(at + long);
}

// siren sounds until quiet() is called.
export function siren() {
  if (loop) return;
  const go = () => {
    buzz([500, 150, 500, 150, 500]);
    if (canSound()) { note(650, 1250, ctx.currentTime, 0.5, 0.9); note(1250, 650, ctx.currentTime + 0.5, 0.5, 0.9); }
  };
  go();
  loop = setInterval(go, 1100);
}
export function quiet() { clearInterval(loop); loop = null; buzz(0); }
export function ping() { if (canSound() && !loop) { note(880, 880, ctx.currentTime, 0.12, 0.3); note(1175, 1175, ctx.currentTime + 0.14, 0.16, 0.3); } buzz(200); }
