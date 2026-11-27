(() => {
  const canvas = document.getElementById('wave');
  const context = canvas.getContext('2d');
  if (!context) return;
  const hero = canvas.closest('.hero');
  const motion = matchMedia('(prefers-reduced-motion: reduce)');
  const colors = ['#f5bd75', '#f3a291', '#e8a0bb', '#ca9be0', '#a7abea', '#8fc9e7', '#91e1d6'];
  let width = 0, height = 0;
  let particles = [], pointer = null;
  let last = null, phaseTime = 0, frame = 0, visible = false;

  function random(index, seed) {
    const value = Math.sin(index * 127.1 + seed * 311.7 + 3.17) * 43758.5453;
    return value - Math.floor(value);
  }

  function resize() {
    const bounds = canvas.getBoundingClientRect();
    const ratio = Math.min(devicePixelRatio || 1, 2);
    width = bounds.width;
    height = bounds.height;
    canvas.width = Math.round(width * ratio);
    canvas.height = Math.round(height * ratio);
    context.setTransform(ratio, 0, 0, ratio, 0, 0);
    const count = Math.max(80, Math.min(520, Math.round(width * .39)));
    particles = Array.from({length: count}, (_, i) => ({
      x: particles[i]?.x ?? random(i, 1), colored: i % 5 < 2, lane: random(i, 2) - .5,
      phase: random(i, 3) * Math.PI * 2, size: 1.4 + random(i, 4) * 1.7,
      speed: 22 + random(i, 5) * 19, alpha: .26 + random(i, 6) * .35, ox: 0, oy: 0,
    }));
    paint(0);
  }

  function paint(dt) {
    if (!width || !height) return;
    phaseTime += dt * .00055;
    context.clearRect(0, 0, width, height);
    for (const particle of particles) {
      const u = particle.x = (particle.x + dt * particle.speed / (width * 1000)) % 1;
      const edge = Math.sin(Math.PI * u);
      const center = height * (.33 + Math.sin(u * 8 - phaseTime) * .055 + Math.cos(u * 15 + phaseTime * .5) * .023);
      const x = u * width;
      const y = center + particle.lane * height * (particle.colored ? .28 : .32)
        + Math.sin(u * 12 + particle.phase + phaseTime) * height * .018
        + (particle.colored ? edge * edge * height * .38 : 0);
      const dx = pointer ? pointer.x - x : 0;
      const dy = pointer ? pointer.y - y : 0;
      const influence = pointer ? Math.max(0, 1 - Math.hypot(dx, dy) / 145) ** 2 : 0;
      const ease = motion.matches ? 1 : 1 - Math.exp(-dt / 95);
      particle.ox += (dx * influence * .38 - particle.ox) * ease;
      particle.oy += (dy * influence * .63 - particle.oy) * ease;
      context.fillStyle = particle.colored ? colors[Math.min(colors.length - 1, Math.floor(u * colors.length))] : '#b4bdca';
      context.globalAlpha = particle.alpha * (particle.colored ? 1 : .68) * Math.min(1, .35 + edge * 1.8);
      context.fillRect(x + particle.ox, y + particle.oy, particle.size, particle.size);
    }
    context.globalAlpha = 1;
  }

  function tick(now) {
    frame = 0;
    if (!visible || motion.matches || document.hidden) {
      last = null;
      return;
    }
    const dt = last === null ? 0 : Math.min(40, now - last);
    last = now;
    paint(dt);
    frame = requestAnimationFrame(tick);
  }

  function update() {
    if (visible && !motion.matches && !document.hidden) {
      if (!frame) frame = requestAnimationFrame(tick);
    } else {
      cancelAnimationFrame(frame);
      frame = 0;
      last = null;
      pointer = null;
      paint(0);
    }
  }

  hero.addEventListener('pointermove', event => {
    if (event.pointerType === 'touch' || motion.matches || !visible) return;
    const bounds = canvas.getBoundingClientRect();
    pointer = {x: event.clientX - bounds.left, y: event.clientY - bounds.top};
  }, {passive: true});
  hero.addEventListener('pointerleave', () => { pointer = null; });
  new ResizeObserver(resize).observe(canvas);
  new IntersectionObserver(([entry]) => { visible = entry.isIntersecting; update(); }).observe(canvas);
  motion.addEventListener('change', update);
  document.addEventListener('visibilitychange', update);
  resize();
})();
