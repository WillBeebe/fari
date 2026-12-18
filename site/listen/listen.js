(() => {
  'use strict';
  const $ = (id) => document.getElementById(id);
  const data = window.FARI_WORKLOAD, graph = window.FariGraph($('graph'), data);
  const modes = [...document.querySelectorAll('[data-mode]')];
  const chapters = [...document.querySelectorAll('[data-chapter]')];
  const tracks = modes.map((button) => $(button.dataset.mode));
  const accents = ['#5edfff', '#ffd58a', '#ff8eaa', '#ffda98', '#ff8874'];
  const sounds = ['Stereo symbols', 'Chamber strings', 'Layered speech', 'Choral film', 'Voice film'];
  // The final synthesis narration revisits earlier studies.
  const branches = [0, -1, 10, 7, 7, 7, 5, 1, 6, 6, 0, 0, 0, 5, 1, 13, 10, 9, 11, 14, 6, 6];
  const highlights = new Map(
    data.captions.filter((c) => c.at >= graph.chapters[2]).map((c, i) => [c, branches[i]]),
  );
  const width = 180;
  const time = (t) =>
    [Math.floor(t / 60), Math.floor(t % 60)].map((n) => String(n).padStart(2, '0')).join(':');
  const bar = $('density'), ctx = bar.getContext('2d');
  const seek = $('seek');
  let index = 0, playing = false, muted = false, position = 0, nextFrame = 0, bins = [];
  let generation = 0, pendingSeek = false;
  function setText(id, s) {
    if ($(id).textContent !== s) $(id).textContent = s;
  }
  function resize() {
    if (!$('stage').classList.contains('film')) graph.resize();
    const ratio = Math.min(3, devicePixelRatio || 1);
    bar.width = Math.round(bar.clientWidth * ratio);
    bar.height = Math.round(bar.clientHeight * ratio);
    ctx.setTransform(ratio, 0, 0, ratio, 0, 0);
    const n = Math.max(1, Math.floor(bar.clientWidth / 3));
    // Heights are the number of overlapping messages in each time interval.
    bins = Array.from(
      { length: n },
      (_, i) =>
        data.events.reduce(
          (count, e) =>
            count + Math.max(0, Math.min(i + 1, e.end * n / width) - Math.max(i, e.at * n / width)),
          0,
        ),
    );
    draw();
  }
  function draw() {
    const t = position, accent = accents[index], portion = t / width;
    const cap = data.captions.findLast((c) => c.at <= t) || data.captions[0];
    const focus = highlights.get(cap) ?? cap.lane;
    const film = current() instanceof HTMLVideoElement;
    const phase = graph.chapters.findLastIndex((at) => at <= t);
    chapters.forEach((b, i) => {
      if (i === phase && !b.hasAttribute('aria-current')) b.setAttribute('aria-current', 'step');
      if (i !== phase) b.removeAttribute('aria-current');
    });
    let description = sounds[index];
    if (!film) {
      const { count, dial, accepted } = graph.draw(t, focus, accent);
      setText('phase', '0' + (phase + 1) + ' / ' + chapters[phase].textContent);
      setText('count', String(count).padStart(3, '0') + ' / 169 messages');
      setText('caption', cap.text);
      description = accepted + ' studies accepted. ' + dial + '. ' + cap.text;
    }
    setText('elapsed', time(t));
    seek.value = t;
    seek.setAttribute(
      'aria-valuetext',
      time(t) + ' of 03:00. ' + description,
    );
    $('needle').style.left = portion * 100 + '%';
    const w = bar.clientWidth, h = bar.clientHeight;
    ctx.clearRect(0, 0, w, h);
    bins.forEach((v, i) => {
      const height = Math.max(2, Math.min(h - 5, 11 * Math.sqrt(v)));
      ctx.fillStyle = i / bins.length < portion ? accent : '#466581';
      ctx.fillRect(w * i / bins.length, (h - height) / 2, 2, height);
    });
  }

  // The selected media element owns the clock. Keep a pending position while
  // its metadata loads, so switching quickly never resets a seek to zero.
  const expand = $('expand');
  function current() {
    return tracks[index];
  }

  function readClock() {
    // A frame can run after readyState changes but before loadedmetadata.
    // Apply the saved position before that frame can read the new clock.
    if (pendingSeek) {
      align();
      return;
    }
    const track = current();
    if (track.readyState && !track.seeking) position = Math.min(width, track.currentTime);
  }

  function tick() {
    if (!playing) return;
    readClock();
    draw();
    nextFrame = requestAnimationFrame(tick);
  }

  function setPlaying(value) {
    playing = value;
    $('play').classList.toggle('on', playing);
    $('play').setAttribute('aria-label', playing ? 'Pause' : 'Play');
    cancelAnimationFrame(nextFrame);
    if (playing) nextFrame = requestAnimationFrame(tick);
  }

  function volume() {
    current().muted = muted;
    $('mute').classList.toggle('on', muted);
    $('mute').setAttribute('aria-label', muted ? 'Unmute' : 'Mute');
  }

  function align() {
    const track = current();
    pendingSeek = !track.readyState;
    if (!pendingSeek && Math.abs(track.currentTime - position) > .03) {
      track.currentTime = position;
    }
  }

  function prepare() {
    const track = current();
    if (!track.src || track.error) {
      if (track.dataset.poster) track.poster = track.dataset.poster;
      track.preload = 'metadata';
      track.src = track.dataset.src;
    }
    align();
  }

  function pause() {
    generation++;
    setPlaying(false);
    current().pause();
    draw();
  }

  function failed() {
    pause();
    setText('notice', 'Playback stopped. Press play to retry or choose another mix.');
  }

  function start() {
    const request = ++generation;
    if (position >= width - .01) position = 0;
    prepare();
    setText('notice', '');
    setPlaying(true);
    current().play().catch(() => {
      if (generation === request) failed();
    });
  }

  function go(t) {
    position = Math.min(width, Math.max(0, t));
    prepare();
    draw();
    if (position === width) pause();
  }

  function choose(i) {
    if (i < 0) i = 0;
    const resume = playing;
    if (resume) readClock();
    generation++;
    setPlaying(false);
    const old = current();
    old.pause();
    if (old instanceof HTMLVideoElement) old.hidden = true;
    index = i;
    pendingSeek = false;
    const next = current();
    const film = next instanceof HTMLVideoElement;
    modes.forEach((b, j) => b.setAttribute('aria-pressed', String(i === j)));
    document.documentElement.style.setProperty('--accent', accents[i]);
    setText('sound', sounds[i]);
    setText('notice', '');
    $('stage').classList.toggle('film', film);
    if (film) next.hidden = false;
    expand.hidden = !film || !(document.fullscreenEnabled || next.webkitEnterFullscreen);
    volume();
    // No parallel video decodes. In particular, a graph-only visit never
    // requests the movie files. A deep link still gets an immediate poster.
    if (film || position > 0) prepare();
    resize();
    if (resume) start();
  }

  tracks.forEach((track) => {
    track.onloadedmetadata = () => {
      if (track === current() && pendingSeek) align();
    };
    track.onended = () => {
      if (track !== current() || !track.ended) return;
      position = width;
      pause();
    };
    track.onerror = () => {
      if (track === current() && track.error) failed();
    };
    // Follow the operating system's media controls and native fullscreen.
    track.onpause = () => {
      if (track === current() && playing && track.paused && !track.ended) pause();
    };
    track.onplay = () => {
      if (track === current() && !track.paused && !playing) setPlaying(true);
    };
    track.onseeked = () => {
      if (track === current() && !track.seeking && !playing) {
        readClock();
        draw();
      }
    };
    if (track instanceof HTMLVideoElement) {
      track.onclick = () => {
        if (!track.controls) $('play').click();
      };
      track.onfullscreenchange = () => {
        track.controls = document.fullscreenElement === track;
      };
      track.onvolumechange = () => {
        if (track === current() && muted !== track.muted) {
          muted = track.muted;
          volume();
        }
      };
    }
  });

  expand.onclick = async () => {
    const film = current();
    try {
      if (document.fullscreenEnabled) await film.requestFullscreen();
      else film.webkitEnterFullscreen();
    } catch {
      setText('notice', 'Fullscreen is unavailable. You can still watch here.');
    }
  };

  modes.forEach((button, i) => {
    button.onclick = () => {
      if (index === i) return;
      choose(i);
      history.replaceState(null, '', '#' + button.dataset.mode);
    };
  });
  function selectFromURL() {
    choose(modes.findIndex((b) => b.dataset.mode === location.hash.slice(1)));
  }
  window.addEventListener('hashchange', selectFromURL);
  chapters.forEach((button, i) => {
    button.dataset.time = time(graph.chapters[i]);
    button.onclick = () => go(graph.chapters[i]);
  });
  seek.oninput = () => go(Number(seek.value));
  $('play').onclick = () => playing ? pause() : start();
  $('reset').onclick = () => go(0);
  $('mute').onclick = () => {
    muted = !muted;
    volume();
  };
  document.addEventListener('keydown', (e) => {
    if (e.altKey || e.metaKey || e.ctrlKey || e.target.matches('button,input,summary,a')) return;
    if (e.code === 'Space') $('play').click();
    else if (e.key === 'ArrowLeft') go(position - 5);
    else if (e.key === 'ArrowRight') go(position + 5);
    else return;
    e.preventDefault();
  });
  selectFromURL();
  const observer = new ResizeObserver(resize);
  observer.observe($('graph'));
  observer.observe(bar);
})();
