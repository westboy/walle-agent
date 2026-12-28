(() => {
  'use strict';

  const root = document.documentElement;
  const hero = document.querySelector('.hero');
  const header = document.querySelector('.site-header');
  const themeToggle = document.querySelector('.theme-toggle');
  const themeIcon = themeToggle?.querySelector('use');
  const themeMeta = document.querySelector('meta[name="theme-color"]');
  const menuToggle = document.querySelector('.menu-toggle');
  const mobileNav = document.querySelector('#mobile-nav');
  const scrollProgress = document.querySelector('.scroll-progress span');
  const toast = document.querySelector('.toast');
  const reduceMotion = window.matchMedia('(prefers-reduced-motion: reduce)');
  const finePointer = window.matchMedia('(pointer: fine)');
  let toastTimer;

  const currentTheme = () => root.dataset.theme === 'light' ? 'light' : 'dark';

  function applyTheme(theme, persist = false) {
    root.dataset.theme = theme;
    themeIcon?.setAttribute('href', theme === 'dark' ? '#i-sun' : '#i-moon');
    themeToggle?.setAttribute('aria-label', theme === 'dark' ? '切换为浅色主题' : '切换为深色主题');
    themeMeta?.setAttribute('content', theme === 'dark' ? '#08080a' : '#f4f2f8');
    if (persist) {
      try {
        localStorage.setItem('walle-site-theme', theme);
      } catch {
        // 隐私模式下 localStorage 可能不可用，本次切换仍然生效。
      }
    }
    window.dispatchEvent(new CustomEvent('walle:theme-change', { detail: { theme } }));
  }

  applyTheme(currentTheme());
  themeToggle?.addEventListener('click', () => applyTheme(currentTheme() === 'dark' ? 'light' : 'dark', true));

  function setMenu(open) {
    if (!menuToggle || !mobileNav) return;
    menuToggle.setAttribute('aria-expanded', String(open));
    menuToggle.setAttribute('aria-label', open ? '关闭导航菜单' : '打开导航菜单');
    mobileNav.hidden = !open;
  }

  menuToggle?.addEventListener('click', () => setMenu(menuToggle.getAttribute('aria-expanded') !== 'true'));
  mobileNav?.querySelectorAll('a').forEach((link) => link.addEventListener('click', () => setMenu(false)));
  document.addEventListener('keydown', (event) => {
    if (event.key === 'Escape') setMenu(false);
  });
  window.addEventListener('resize', () => {
    if (window.innerWidth > 820) setMenu(false);
  }, { passive: true });

  function updateScroll() {
    const max = Math.max(1, root.scrollHeight - window.innerHeight);
    const progress = Math.min(1, Math.max(0, window.scrollY / max));
    if (scrollProgress) scrollProgress.style.width = `${progress * 100}%`;
    header?.classList.toggle('is-scrolled', window.scrollY > 12);
  }
  updateScroll();
  window.addEventListener('scroll', updateScroll, { passive: true });
  window.addEventListener('resize', updateScroll, { passive: true });

  const revealTargets = Array.from(document.querySelectorAll(
    '.section-top, .playground-heading, .pipeline, .pipeline-readouts, .system-heading, .constellation, .local-grid, .final-cta-inner',
  ));
  if ('IntersectionObserver' in window && !reduceMotion.matches) {
    root.classList.add('js');
    revealTargets.forEach((item) => item.classList.add('reveal'));
    const revealObserver = new IntersectionObserver((entries) => {
      entries.forEach((entry) => {
        if (!entry.isIntersecting) return;
        entry.target.classList.add('is-visible');
        revealObserver.unobserve(entry.target);
      });
    }, { threshold: 0.12, rootMargin: '0px 0px -36px' });
    revealTargets.forEach((item) => revealObserver.observe(item));
  }

  function showToast(message) {
    if (!toast) return;
    window.clearTimeout(toastTimer);
    toast.textContent = message;
    toast.classList.add('is-visible');
    toastTimer = window.setTimeout(() => toast.classList.remove('is-visible'), 2600);
  }

  /* Canvas execution reactor */
  const canvas = document.querySelector('#core-canvas');
  const context = canvas?.getContext('2d', { alpha: true });
  const coreState = document.querySelector('[data-core-state]');
  const coreMode = document.querySelector('[data-core-mode]');
  let canvasWidth = 0;
  let canvasHeight = 0;
  let particles = [];
  let dust = [];
  let stars = [];
  let burst = [];
  let logoTargets = [];
  let checkTargets = [];
  let animationFrame = 0;
  let canvasMode = 'idle';
  let modeChangedAt = performance.now();
  let activeRunStage = -1;
  let layout = { cx: 0, cy: 0, scale: 260 };
  let pointer = { x: 0, y: 0, tx: 0, ty: 0, px: 0, py: 0, inside: false };
  let palette = {};
  let lastFrame = performance.now();

  function updatePalette() {
    palette = currentTheme() === 'light'
      ? { purple: '#6e56f7', lime: '#5b8c00', cyan: '#0891b2', text: '#17141e', line: '46, 32, 78', black: '#17141e' }
      : { purple: '#987cff', lime: '#c6ff5e', cyan: '#67e8f9', text: '#f5f3fb', line: '255, 255, 255', black: '#050507' };
  }
  updatePalette();
  window.addEventListener('walle:theme-change', () => {
    updatePalette();
    if (reduceMotion.matches && context) drawCore(performance.now(), 16);
  });

  function rgba(hex, alpha) {
    const value = hex.replace('#', '');
    const r = parseInt(value.slice(0, 2), 16);
    const g = parseInt(value.slice(2, 4), 16);
    const b = parseInt(value.slice(4, 6), 16);
    return `rgba(${r}, ${g}, ${b}, ${alpha})`;
  }

  function sampleShape(draw, size = 220, filter = null) {
    const offscreen = document.createElement('canvas');
    offscreen.width = size;
    offscreen.height = size;
    const offContext = offscreen.getContext('2d', { willReadFrequently: true });
    if (!offContext) return [];
    offContext.save();
    offContext.translate(size / 2, size / 2);
    draw(offContext, size);
    offContext.restore();
    const data = offContext.getImageData(0, 0, size, size).data;
    const points = [];
    for (let y = 0; y < size; y += 3) {
      for (let x = 0; x < size; x += 3) {
        const index = (y * size + x) * 4;
        const r = data[index];
        const g = data[index + 1];
        const b = data[index + 2];
        const a = data[index + 3];
        if (a < 50 || (filter && !filter(r, g, b, a))) continue;
        points.push({ x: (x - size / 2) / size, y: (y - size / 2) / size, tone: (r + g + b) / 765 });
      }
    }
    return points;
  }

  function buildShapes() {
    const image = new Image();
    image.decoding = 'async';
    image.onload = () => {
      logoTargets = sampleShape((ctx, size) => {
        ctx.drawImage(image, -size / 2, -size / 2, size, size);
      }, 240, (r, g, b) => Math.min(r, g, b) < 205);
      checkTargets = sampleShape((ctx) => {
        ctx.strokeStyle = '#ffffff';
        ctx.lineWidth = 24;
        ctx.lineCap = 'round';
        ctx.lineJoin = 'round';
        ctx.beginPath();
        ctx.moveTo(-72, -2);
        ctx.lineTo(-22, 48);
        ctx.lineTo(76, -58);
        ctx.stroke();
      }, 220);
      if (particles.length) assignTargets(canvasMode);
      if (reduceMotion.matches && context) drawCore(performance.now(), 16);
    };
    image.src = './assets/walle.svg';
  }

  function sphereTargets(count) {
    return Array.from({ length: count }, (_, index) => {
      const angle = index * 2.399963;
      const radius = Math.sqrt((index + 0.5) / count);
      return { x: Math.cos(angle) * radius * 0.42, y: Math.sin(angle) * radius * 0.42, tone: 0.5 + radius * 0.4 };
    });
  }

  function targetForMode(mode) {
    if (mode === 'done' && checkTargets.length) return checkTargets;
    if (mode === 'idle' && logoTargets.length) return logoTargets;
    return sphereTargets(particles.length || 900);
  }

  function assignTargets(mode = canvasMode) {
    const source = targetForMode(mode);
    if (!source.length) return;
    particles.forEach((particle, index) => {
      const point = source[index % source.length];
      const jitter = source.length < particles.length ? 2.4 : 0.7;
      particle.nx = point.x + (Math.random() - 0.5) * jitter / layout.scale;
      particle.ny = point.y + (Math.random() - 0.5) * jitter / layout.scale;
      particle.tx = layout.cx + particle.nx * layout.scale;
      particle.ty = layout.cy + particle.ny * layout.scale;
      particle.tone = point.tone;
    });
  }

  function initParticles() {
    const count = window.innerWidth <= 820 ? 620 : 1080;
    particles = Array.from({ length: count }, (_, index) => ({
      x: layout.cx + (Math.random() - 0.5) * canvasWidth * 0.82,
      y: layout.cy + (Math.random() - 0.5) * canvasHeight * 0.82,
      tx: layout.cx,
      ty: layout.cy,
      nx: 0,
      ny: 0,
      size: Math.random() < 0.1 ? 2.1 : Math.random() * 1.2 + 0.55,
      alpha: Math.random() * 0.52 + 0.38,
      depth: Math.random() * 1.4 + 0.4,
      seed: Math.random() * Math.PI * 2,
      angle: Math.random() * Math.PI * 2,
      radius: Math.random(),
      speed: Math.random() * 0.62 + 0.42,
      tone: Math.random(),
      color: index % 11,
    }));
    assignTargets(canvasMode);
  }

  function initDust() {
    const count = window.innerWidth <= 820 ? 360 : 720;
    dust = Array.from({ length: count }, (_, index) => ({
      angle: Math.random() * Math.PI * 2,
      radius: 0.84 + Math.random() * 1.08,
      speed: 0.16 + Math.random() * 0.58,
      size: 0.45 + Math.random() * 1.45,
      alpha: 0.16 + Math.random() * 0.52,
      depth: 0.5 + Math.random() * 1.25,
      seed: Math.random() * Math.PI * 2,
      color: index % 13,
      frame: null,
    }));
  }

  function initStars() {
    const count = window.innerWidth <= 820 ? 70 : 120;
    stars = Array.from({ length: count }, () => ({
      x: Math.random(),
      y: Math.random(),
      size: Math.random() * 1.2 + 0.25,
      alpha: Math.random() * 0.42 + 0.08,
      depth: Math.random() * 1.8 + 0.2,
      seed: Math.random() * Math.PI * 2,
      twinkle: Math.random() * 1.4 + 0.35,
    }));
  }

  function resizeCanvas() {
    if (!canvas || !context || !hero) return;
    const rect = hero.getBoundingClientRect();
    canvasWidth = Math.max(1, rect.width);
    canvasHeight = Math.max(1, rect.height);
    const dpr = Math.min(window.devicePixelRatio || 1, 1.75);
    canvas.width = Math.round(canvasWidth * dpr);
    canvas.height = Math.round(canvasHeight * dpr);
    context.setTransform(dpr, 0, 0, dpr, 0, 0);
    const mobile = window.innerWidth <= 820;
    const tablet = window.innerWidth <= 1100;
    const coreY = mobile ? (window.innerWidth <= 480 ? 0.56 : 0.60) : 0.43;
    layout = {
      cx: canvasWidth * (mobile ? 0.5 : tablet ? 0.68 : 0.72),
      cy: canvasHeight * coreY,
      scale: mobile ? Math.min(canvasWidth * 0.44, 210) : Math.min(canvasWidth * 0.22, 300),
    };
    if (!particles.length) initParticles();
    else assignTargets(canvasMode);
    if (!dust.length) initDust();
    if (!stars.length) initStars();
    if (reduceMotion.matches) drawCore(performance.now(), 16);
  }

  function setCanvasMode(mode) {
    canvasMode = mode;
    modeChangedAt = performance.now();
    if (mode !== 'running') assignTargets(mode);
    if (mode !== 'done') burst = [];
    if (mode === 'done') {
      burst = Array.from({ length: 96 }, (_, index) => {
        const angle = (index / 96) * Math.PI * 2 + Math.random() * 0.18;
        const speed = 70 + Math.random() * 230;
        return {
          x: layout.cx,
          y: layout.cy,
          vx: Math.cos(angle) * speed,
          vy: Math.sin(angle) * speed * 0.72,
          size: 0.8 + Math.random() * 2.2,
          alpha: 0.5 + Math.random() * 0.5,
          born: modeChangedAt,
          life: 900 + Math.random() * 700,
        };
      });
    }
    if (coreState) coreState.textContent = mode === 'running' ? 'ACTIVE' : mode === 'done' ? 'DONE' : 'READY';
    if (coreMode) coreMode.textContent = mode === 'running' ? 'EXECUTING' : mode === 'done' ? 'VERIFIED' : 'STANDBY';
    if (reduceMotion.matches && context) drawCore(performance.now(), 16);
  }

  function drawStars(time) {
    stars.forEach((star) => {
      const x = (star.x * canvasWidth + pointer.x * star.depth * 8 + canvasWidth) % canvasWidth;
      const y = (star.y * canvasHeight + pointer.y * star.depth * 5 + canvasHeight) % canvasHeight;
      const alpha = star.alpha * (0.62 + Math.sin(time * 0.001 * star.twinkle + star.seed) * 0.38);
      context.fillStyle = rgba(star.color || palette.text, alpha);
      context.fillRect(x, y, star.size, star.size);
    });
  }

  function drawAmbient() {
    const accent = canvasMode === 'done' ? palette.lime : palette.purple;
    const glow = context.createRadialGradient(layout.cx, layout.cy, 0, layout.cx, layout.cy, layout.scale * 2.1);
    glow.addColorStop(0, rgba(accent, canvasMode === 'idle' ? 0.12 : 0.18));
    glow.addColorStop(0.34, rgba(accent, 0.045));
    glow.addColorStop(1, rgba(accent, 0));
    context.fillStyle = glow;
    context.fillRect(layout.cx - layout.scale * 2.2, layout.cy - layout.scale * 2.2, layout.scale * 4.4, layout.scale * 4.4);

    const cyanGlow = context.createRadialGradient(
      layout.cx + layout.scale * 0.72,
      layout.cy - layout.scale * 0.34,
      0,
      layout.cx + layout.scale * 0.72,
      layout.cy - layout.scale * 0.34,
      layout.scale * 0.9,
    );
    cyanGlow.addColorStop(0, rgba(palette.cyan, 0.055));
    cyanGlow.addColorStop(1, rgba(palette.cyan, 0));
    context.fillStyle = cyanGlow;
    context.fillRect(layout.cx, layout.cy - layout.scale * 1.3, layout.scale * 1.8, layout.scale * 1.8);
  }

  function updateDust(time, dt) {
    const energy = canvasMode === 'running' ? 2.5 : canvasMode === 'done' ? 1.35 : 1;
    dust.forEach((particle) => {
      particle.angle += dt * 0.001 * particle.speed * energy;
      const radius = layout.scale * particle.radius * (1 + Math.sin(time * 0.0007 + particle.seed) * 0.018);
      const depth = Math.sin(particle.angle);
      particle.frame = {
        x: layout.cx + Math.cos(particle.angle) * radius * 1.3 + pointer.x * particle.depth * 7,
        y: layout.cy + Math.sin(particle.angle) * radius * 0.34 + pointer.y * particle.depth * 5,
        depth,
        radius,
      };
    });
  }

  function drawOrbitArcs(time) {
    const accent = canvasMode === 'done' ? palette.lime : palette.purple;
    context.save();
    context.translate(layout.cx, layout.cy);
    context.rotate(-0.16);
    for (let i = 0; i < 3; i += 1) {
      const radius = layout.scale * (0.94 + i * 0.2);
      context.strokeStyle = rgba(i === 1 ? palette.cyan : accent, canvasMode === 'running' ? 0.2 : 0.1);
      context.lineWidth = i === 1 ? 1.2 : 0.8;
      context.setLineDash(i === 1 ? [2, 9] : []);
      context.lineDashOffset = -time * 0.008 * (i % 2 ? -1 : 1);
      context.beginPath();
      context.ellipse(0, 0, radius * 1.3, radius * 0.34, 0, 0, Math.PI * 2);
      context.stroke();
    }
    context.restore();
  }

  function drawDust(front) {
    const lightTheme = currentTheme() === 'light';
    context.save();
    context.globalCompositeOperation = lightTheme ? 'source-over' : 'lighter';
    dust.forEach((particle) => {
      const frame = particle.frame;
      if (!frame || (frame.depth >= 0) !== front) return;
      const previousAngle = particle.angle - 0.035 * particle.speed * (canvasMode === 'running' ? 2.5 : 1);
      const previousX = layout.cx + Math.cos(previousAngle) * frame.radius * 1.3 + pointer.x * particle.depth * 7;
      const previousY = layout.cy + Math.sin(previousAngle) * frame.radius * 0.34 + pointer.y * particle.depth * 5;
      let color = palette.purple;
      if (canvasMode === 'done') color = particle.color === 0 ? palette.text : palette.lime;
      else if (particle.color === 0) color = palette.cyan;
      else if (particle.color === 1) color = palette.text;
      const depthAlpha = 0.38 + (frame.depth + 1) * 0.31;
      const alpha = particle.alpha * depthAlpha * (front ? 1 : 0.55);
      context.strokeStyle = rgba(color, alpha * 0.62);
      context.lineWidth = particle.size * 0.72;
      context.beginPath();
      context.moveTo(previousX, previousY);
      context.lineTo(frame.x, frame.y);
      context.stroke();
      context.fillStyle = rgba(color, alpha);
      const size = particle.size * (0.72 + (frame.depth + 1) * 0.28);
      context.fillRect(frame.x, frame.y, size, size);
    });
    context.restore();
  }

  function drawCoreShadow() {
    const accent = canvasMode === 'done' ? palette.lime : palette.purple;
    const radius = layout.scale * 0.78;
    const shadow = context.createRadialGradient(layout.cx, layout.cy, radius * 0.12, layout.cx, layout.cy, radius);
    shadow.addColorStop(0, palette.black);
    shadow.addColorStop(0.58, palette.black);
    shadow.addColorStop(0.76, rgba(accent, 0.12));
    shadow.addColorStop(1, rgba(accent, 0));
    context.fillStyle = shadow;
    context.beginPath();
    context.arc(layout.cx, layout.cy, radius, 0, Math.PI * 2);
    context.fill();
    context.strokeStyle = rgba(accent, canvasMode === 'running' ? 0.42 : 0.24);
    context.lineWidth = 1;
    context.beginPath();
    context.arc(layout.cx, layout.cy, radius * 0.67, 0, Math.PI * 2);
    context.stroke();
  }

  function drawCoreParticles(time) {
    const seconds = time / 1000;
    const lightTheme = currentTheme() === 'light';
    context.save();
    context.globalCompositeOperation = lightTheme ? 'source-over' : 'lighter';
    particles.forEach((particle, index) => {
      let targetX = particle.tx;
      let targetY = particle.ty;
      if (canvasMode === 'idle') {
        targetX += Math.sin(seconds * 0.72 + particle.seed) * 2.1;
        targetY += Math.cos(seconds * 0.61 + particle.seed * 1.3) * 2.1;
      } else if (canvasMode === 'running') {
        const angle = particle.angle + seconds * particle.speed * (2.1 + activeRunStage * 0.22);
        const radius = layout.scale * (0.16 + particle.radius * 0.61);
        targetX = layout.cx + Math.cos(angle) * radius * 1.16;
        targetY = layout.cy + Math.sin(angle) * radius * 0.6 + Math.sin(angle * 3 + particle.seed) * layout.scale * 0.028;
      } else {
        targetX += Math.sin(seconds * 1.25 + particle.seed) * 0.75;
        targetY += Math.cos(seconds * 1.08 + particle.seed) * 0.75;
      }
      const easing = canvasMode === 'running' ? 0.072 : 0.084;
      particle.x += (targetX - particle.x) * easing;
      particle.y += (targetY - particle.y) * easing;
      let drawX = particle.x + pointer.x * particle.depth * 9;
      let drawY = particle.y + pointer.y * particle.depth * 6;
      if (pointer.inside) {
        const dx = pointer.px - drawX;
        const dy = pointer.py - drawY;
        const distance = Math.sqrt(dx * dx + dy * dy);
        if (distance > 0 && distance < 150) {
          const force = (1 - distance / 150) * 12;
          drawX += (dx / distance) * force;
          drawY += (dy / distance) * force;
        }
      }
      let color = palette.purple;
      if (canvasMode === 'done') color = index % 8 === 0 ? palette.text : palette.lime;
      else if (canvasMode === 'running' && index % 12 === 0) color = palette.cyan;
      else if (index % 19 === 0) color = palette.text;
      const alpha = particle.alpha * (canvasMode === 'idle' ? 0.84 : 0.94);
      context.fillStyle = rgba(color, alpha);
      context.fillRect(drawX, drawY, particle.size, particle.size);
    });
    context.restore();
  }

  function drawInputBeam(time) {
    const mobile = window.innerWidth <= 820;
    const startX = canvasWidth * 0.5;
    const startY = canvasHeight - (mobile ? 150 : 132);
    const endX = layout.cx;
    const endY = layout.cy + layout.scale * 0.12;
    const controlOneX = startX;
    const controlOneY = startY - canvasHeight * 0.16;
    const controlTwoX = endX;
    const controlTwoY = endY + canvasHeight * 0.16;
    const accent = canvasMode === 'done' ? palette.lime : palette.purple;
    const active = canvasMode !== 'idle';
    const gradient = context.createLinearGradient(startX, startY, endX, endY);
    gradient.addColorStop(0, rgba(accent, active ? 0.42 : 0.08));
    gradient.addColorStop(0.55, rgba(palette.cyan, active ? 0.24 : 0.025));
    gradient.addColorStop(1, rgba(accent, active ? 0.62 : 0.12));
    context.save();
    context.strokeStyle = gradient;
    context.lineWidth = active ? 1.2 : 0.7;
    context.setLineDash([2, 10]);
    context.lineDashOffset = -time * (active ? 0.045 : 0.012);
    context.beginPath();
    context.moveTo(startX, startY);
    context.bezierCurveTo(controlOneX, controlOneY, controlTwoX, controlTwoY, endX, endY);
    context.stroke();
    context.setLineDash([]);
    if (active) {
      for (let i = 0; i < 8; i += 1) {
        const t = (time * 0.00034 + i / 8) % 1;
        const inverse = 1 - t;
        const x = inverse * inverse * inverse * startX + 3 * inverse * inverse * t * controlOneX + 3 * inverse * t * t * controlTwoX + t * t * t * endX;
        const y = inverse * inverse * inverse * startY + 3 * inverse * inverse * t * controlOneY + 3 * inverse * t * t * controlTwoY + t * t * t * endY;
        context.fillStyle = rgba(i % 3 === 0 ? palette.cyan : accent, 0.72);
        context.fillRect(x - 1.5, y - 1.5, 3, 3);
      }
    }
    context.restore();
  }

  function drawStageArcs(time) {
    if (canvasMode !== 'running') return;
    context.save();
    const radius = layout.scale * 0.88;
    for (let i = 0; i < 4; i += 1) {
      const start = -Math.PI * 0.92 + i * Math.PI * 0.5;
      const active = i === activeRunStage;
      const done = i < activeRunStage;
      context.strokeStyle = rgba(done ? palette.lime : palette.purple, active ? 0.82 : done ? 0.42 : 0.12);
      context.lineWidth = active ? 2.4 : 1.2;
      context.lineCap = 'round';
      context.beginPath();
      context.arc(layout.cx, layout.cy, radius, start, start + Math.PI * 0.31);
      context.stroke();
      if (active) {
        const packetAngle = start + ((time * 0.0014) % 1) * Math.PI * 0.31;
        context.fillStyle = rgba(palette.cyan, 0.9);
        context.beginPath();
        context.arc(layout.cx + Math.cos(packetAngle) * radius, layout.cy + Math.sin(packetAngle) * radius, 2.4, 0, Math.PI * 2);
        context.fill();
      }
    }
    context.restore();
  }

  function drawBurst(time, dt) {
    if (canvasMode === 'done') {
      const elapsed = (time - modeChangedAt) / 1000;
      if (elapsed < 1.25) {
        const progress = elapsed / 1.25;
        context.strokeStyle = rgba(palette.lime, (1 - progress) * 0.52);
        context.lineWidth = 1.4;
        context.beginPath();
        context.arc(layout.cx, layout.cy, layout.scale * (0.42 + progress * 1.05), 0, Math.PI * 2);
        context.stroke();
      }
    }
    burst = burst.filter((particle) => time - particle.born < particle.life);
    burst.forEach((particle) => {
      const age = (time - particle.born) / 1000;
      particle.x += particle.vx * dt * 0.001;
      particle.y += particle.vy * dt * 0.001;
      particle.vy += 18 * dt * 0.001;
      const alpha = particle.alpha * Math.max(0, 1 - age / (particle.life / 1000));
      context.fillStyle = rgba(particle.color || palette.lime, alpha);
      context.fillRect(particle.x, particle.y, particle.size, particle.size);
    });
  }

  function drawCore(time, dt = 16) {
    if (!context) return;
    context.clearRect(0, 0, canvasWidth, canvasHeight);
    pointer.x += (pointer.tx - pointer.x) * 0.045;
    pointer.y += (pointer.ty - pointer.y) * 0.045;
    drawAmbient();
    drawStars(time);
    updateDust(time, dt);
    drawOrbitArcs(time);
    drawDust(false);
    drawCoreShadow();
    drawCoreParticles(time);
    drawDust(true);
    drawInputBeam(time);
    drawStageArcs(time);
    drawBurst(time, dt);
  }

  function animationLoop(time) {
    const dt = Math.min(34, Math.max(0, time - lastFrame));
    lastFrame = time;
    drawCore(time, dt);
    animationFrame = window.requestAnimationFrame(animationLoop);
  }

  function startCanvas() {
    window.cancelAnimationFrame(animationFrame);
    if (!context) return;
    lastFrame = performance.now();
    if (reduceMotion.matches) drawCore(performance.now(), 16);
    else animationFrame = window.requestAnimationFrame(animationLoop);
  }

  if (canvas && context && hero) {
    resizeCanvas();
    buildShapes();
    startCanvas();
    window.addEventListener('resize', resizeCanvas, { passive: true });
    if ('ResizeObserver' in window) new ResizeObserver(resizeCanvas).observe(hero);
    if (finePointer.matches && !reduceMotion.matches) {
      hero.addEventListener('pointermove', (event) => {
        const rect = hero.getBoundingClientRect();
        const x = (event.clientX - rect.left) / rect.width;
        const y = (event.clientY - rect.top) / rect.height;
        pointer.tx = x * 2 - 1;
        pointer.ty = y * 2 - 1;
        pointer.px = event.clientX - rect.left;
        pointer.py = event.clientY - rect.top;
        pointer.inside = true;
      }, { passive: true });
      hero.addEventListener('pointerleave', () => {
        pointer.tx = 0;
        pointer.ty = 0;
        pointer.inside = false;
      });
    }
  }

  document.addEventListener('visibilitychange', () => {
    if (document.hidden) window.cancelAnimationFrame(animationFrame);
    else startCanvas();
  });

  reduceMotion.addEventListener?.('change', () => {
    startCanvas();
    if (reduceMotion.matches) {
      root.classList.remove('js');
      revealTargets.forEach((item) => item.classList.add('is-visible'));
      if (context) drawCore(performance.now(), 16);
    }
  });

  /* Command demo */
  const commandForm = document.querySelector('#command-form');
  const commandInput = document.querySelector('#command-input');
  const runButtonLabel = document.querySelector('[data-run-button-label]');
  const runStatus = document.querySelector('[data-run-status]');
  const runHud = document.querySelector('[data-run-hud]');
  const hudStages = Array.from(document.querySelectorAll('[data-stage]'));
  const stageStatus = ['读取上下文', '计划已就绪', '在工作区执行', '验证交付结果'];
  let runState = 'idle';
  let runTimers = [];

  function clearRunTimers() {
    runTimers.forEach((timer) => window.clearTimeout(timer));
    runTimers = [];
  }

  function renderHudStage(index) {
    activeRunStage = index;
    hudStages.forEach((stage, stageIndex) => {
      stage.classList.toggle('is-active', stageIndex === index);
      stage.classList.toggle('is-done', stageIndex < index);
    });
    runHud?.style.setProperty('--progress', `${((index + 1) / hudStages.length) * 100}%`);
    if (runStatus) runStatus.textContent = stageStatus[index] || '等待任务';
    if (reduceMotion.matches && context) drawCore(performance.now());
  }

  function finishRun() {
    runState = 'done';
    if (hero) hero.dataset.runState = 'done';
    if (commandForm) commandForm.dataset.state = 'done';
    if (runButtonLabel) runButtonLabel.textContent = '再来一次';
    if (runStatus) runStatus.textContent = '交付已验证';
    hudStages.forEach((stage) => {
      stage.classList.remove('is-active');
      stage.classList.add('is-done');
    });
    runHud?.style.setProperty('--progress', '100%');
    setCanvasMode('done');
    showToast('演示完成 · 真实任务将在你的工作区执行');
  }

  function runCommand(rawCommand) {
    const command = String(rawCommand || '').trim();
    if (!command) {
      commandInput?.focus();
      return;
    }
    if (runState === 'running') return;
    clearRunTimers();
    if (commandInput) commandInput.value = command;
    runState = 'running';
    if (hero) hero.dataset.runState = 'running';
    if (commandForm) commandForm.dataset.state = 'running';
    if (runButtonLabel) runButtonLabel.textContent = '执行中';
    hudStages.forEach((stage) => stage.classList.remove('is-done', 'is-active'));
    setCanvasMode('running');
    let stage = -1;
    const advance = () => {
      stage += 1;
      if (stage >= hudStages.length) {
        finishRun();
        return;
      }
      renderHudStage(stage);
      runTimers.push(window.setTimeout(advance, reduceMotion.matches ? 180 : 760));
    };
    advance();
  }

  commandForm?.addEventListener('submit', (event) => {
    event.preventDefault();
    runCommand(commandInput?.value);
  });

  document.querySelector('.core-trigger')?.addEventListener('click', () => runCommand(commandInput?.value));

  document.querySelectorAll('[data-command]').forEach((button) => {
    button.addEventListener('click', () => runCommand(button.dataset.command));
  });

  document.addEventListener('keydown', (event) => {
    const target = event.target;
    const typing = target instanceof HTMLElement && (target.matches('input, textarea, select') || target.isContentEditable);
    if (event.key === '/' && !typing) {
      event.preventDefault();
      commandInput?.focus();
      commandInput?.select();
    }
  });

  /* Pipeline playground */
  const pipeline = document.querySelector('.pipeline');
  const pipelineNodes = Array.from(document.querySelectorAll('[data-pipeline-step]'));
  const readouts = Array.from(document.querySelectorAll('[data-readout]'));
  let pipelineIndex = 0;
  let pipelineTimer = 0;
  let pipelineVisible = false;

  function activatePipeline(index) {
    pipelineIndex = index;
    pipeline?.setAttribute('data-active-step', String(index));
    pipelineNodes.forEach((node, nodeIndex) => {
      const active = nodeIndex === index;
      node.classList.toggle('is-active', active);
      node.setAttribute('aria-pressed', String(active));
    });
    readouts.forEach((readout, readoutIndex) => {
      readout.classList.toggle('is-active', readoutIndex === index);
    });
  }

  function stopPipelineAuto() {
    window.clearInterval(pipelineTimer);
    pipelineTimer = 0;
  }

  function startPipelineAuto() {
    stopPipelineAuto();
    if (reduceMotion.matches || !pipelineVisible) return;
    pipelineTimer = window.setInterval(() => activatePipeline((pipelineIndex + 1) % pipelineNodes.length), 3600);
  }

  pipelineNodes.forEach((node, index) => {
    node.addEventListener('click', () => {
      activatePipeline(index);
      startPipelineAuto();
    });
    node.addEventListener('mouseenter', stopPipelineAuto);
    node.addEventListener('mouseleave', startPipelineAuto);
    node.addEventListener('focus', stopPipelineAuto);
    node.addEventListener('blur', startPipelineAuto);
  });

  if (pipeline && 'IntersectionObserver' in window) {
    const pipelineObserver = new IntersectionObserver((entries) => {
      pipelineVisible = entries[0]?.isIntersecting || false;
      if (pipelineVisible) startPipelineAuto();
      else stopPipelineAuto();
    }, { threshold: 0.25 });
    pipelineObserver.observe(pipeline);
  }

  /* Local device tilt */
  const localVisual = document.querySelector('.local-visual');
  if (localVisual && finePointer.matches && !reduceMotion.matches) {
    localVisual.addEventListener('pointermove', (event) => {
      const rect = localVisual.getBoundingClientRect();
      const x = (event.clientX - rect.left) / rect.width - 0.5;
      const y = (event.clientY - rect.top) / rect.height - 0.5;
      localVisual.style.setProperty('--ry', `${x * 7}deg`);
      localVisual.style.setProperty('--rx', `${y * -5}deg`);
    }, { passive: true });
    localVisual.addEventListener('pointerleave', () => {
      localVisual.style.setProperty('--ry', '0deg');
      localVisual.style.setProperty('--rx', '0deg');
    });
  }
})();
