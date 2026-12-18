// All state is reconstructed from elapsed events, including when seeking backwards.
window.FariGraph = (canvas, data) => {
  const { topics, events } = data;
  const ctx = canvas.getContext('2d');
  const reduced = matchMedia('(prefers-reduced-motion: reduce)');
  const quota = events.find((e) => e.run === 1 && e.op === 'board_post').at;
  const merge = events.find((e) => e.lane === 15).at;
  const checking = events.find((e) => e.at > merge && e.op === 'board_post').at;
  const chapters = [0, events.find((e) => e.run === 2).at, merge, checking];
  const coral = '#ff987b', cyan = '#5edfff', mint = '#64edbd', lilac = '#c4a8ff', gold = '#ffd58a';
  const paper = '#edf7ff', dim = '#a2b9cf', base = '#0b1927', track = '#33526b';
  const tau = 2 * Math.PI;
  const clamp = (v) => Math.max(0, Math.min(1, v));
  const pad = (n) => String(n).padStart(2, '0');
  const rows = topics.map((_, i) => events.filter((e) => e.lane === i));
  let w, h, small, tiny, step, top, r, cx, cy, x0, x1, x2, x3, x4;
  function resize() {
    const dpr = Math.min(3, devicePixelRatio || 1);
    w = canvas.clientWidth;
    h = canvas.clientHeight;
    canvas.width = Math.round(w * dpr);
    canvas.height = Math.round(h * dpr);
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    ctx.textBaseline = 'middle';
    ctx.lineCap = ctx.lineJoin = 'round';
    small = w < 810;
    tiny = w < 545;
    top = tiny ? 32 : 41;
    step = (h - top - (tiny ? 36 : 20)) / 14;
    r = Math.min(w * (tiny ? .087 : .082), h * .22);
    cx = w * (tiny ? .885 : .875);
    cy = top + step * 7;
    x0 = small ? Math.max(124, w * .244) : Math.max(177, w * .175);
    const span = cx - r - x0;
    x1 = x0 + span * (tiny ? .10 : .118);
    x2 = x0 + span * .4;
    x3 = x0 + span * .686;
    x4 = x0 + span * (small ? .78 : .88);
  }
  function text(str, x, y, col, size, align = 'center', mono = false, max = w, weight = 500) {
    ctx.textAlign = align;
    ctx.fillStyle = col;
    ctx.font = weight + ' ' + size + 'px ' +
      (mono ? 'ui-monospace,Menlo,monospace' : '"Avenir Next",system-ui,sans-serif');
    ctx.fillText(str, x, y, max);
  }
  function line(a, b, x, y, col, width = 1) {
    ctx.beginPath();
    ctx.moveTo(a, b);
    ctx.lineTo(x, y);
    ctx.strokeStyle = col;
    ctx.lineWidth = width;
    ctx.stroke();
  }
  function arc(x, y, radius, col, width = 1, a = 0, b = tau, fill = false) {
    ctx.beginPath();
    ctx.arc(x, y, radius, a, b);
    if (fill) {
      ctx.fillStyle = col;
      ctx.fill();
    } else {
      ctx.strokeStyle = col;
      ctx.lineWidth = width;
      ctx.stroke();
    }
  }
  function dot(x, y, col, s = 1) {
    ctx.shadowBlur = s * 12;
    ctx.shadowColor = col;
    arc(x, y, 3 * s, col, 1, 0, tau, true);
    ctx.shadowBlur = 0;
    arc(x, y, 1.7 * s, paper, 1, 0, tau, true);
  }
  function pulse(a, b, y, p, color) {
    const x = a + (b - a) * p, d = x - Math.sign(b - a) * Math.min(25, Math.abs(b - a) * .28);
    const grad = ctx.createLinearGradient(d, y, x, y);
    grad.addColorStop(0, color + '00');
    grad.addColorStop(1, color);
    ctx.globalAlpha = clamp(Math.min(p, 1 - p) * 9);
    line(d, y, x, y, grad, 2);
    dot(x, y, color, tiny ? .65 : .93);
    ctx.globalAlpha = 1;
  }
  function node(x, y, col, label, sym, age) {
    const n = Math.min(step * .34, small ? 6 : 8);
    if (!label) {
      arc(x, y, n * .64, base, 1, 0, tau, true);
      arc(x, y, n * .64, col + '94', 1.2);
      return;
    }
    if (age >= 0 && age < .95 && !reduced.matches) {
      ctx.globalAlpha = clamp(.95 - age);
      arc(x, y, n + age * 11, col, 1);
      ctx.globalAlpha = 1;
    }
    arc(x, y, n, base, 1, 0, tau, true);
    arc(x, y, n, col, 1.25);
    const a = n * .48;
    if (sym === 'pass') {
      line(x - a, y, x - a * .2, y + a * .72, col, 1.4);
      line(x - a * .2, y + a * .72, x + a * 1.05, y - a * .78, col, 1.4);
    } else if (sym === 'stop') {
      line(x - a, y - a, x + a, y + a, col, 1.4);
      line(x - a, y + a, x + a, y - a, col, 1.4);
    } else if (sym === 'retry') {
      line(x + a * .6, y - a, x - a * .67, y, col, 1.8);
      line(x - a * .67, y, x + a * .6, y + a, col, 1.8);
    } else arc(x, y, n * .35, col, 1, 0, tau, true);
    if (!small) {
      const size = Math.min(12, w * .0118), width = size * .605 * label.length;
      ctx.fillStyle = base;
      ctx.fillRect(x + n + 2, y - 8, width + 10, 16);
      text(label, x + n + 7, y + .5, col, size, 'left', true);
    }
  }
  function ring(t, radius) {
    return [cx + Math.sin(t) * radius, cy - Math.cos(t) * radius];
  }
  function draw(t, focus, accent) {
    ctx.clearRect(0, 0, w, h);
    const live = events.filter((e) => e.at <= t);
    const active = live.filter((e) => e.end > t);
    const last = live.findLast((e) => e.lane === 15);
    const header = tiny ? 9 : small ? 10 : Math.min(13, w * .013);
    text(tiny ? 'BRANCH' : 'RESEARCH BRANCH', 4, 17, dim, header, 'left', true);
    for (
      const [x, l, c] of [
        [x1, tiny ? 'SEND' : 'DISPATCH', coral],
        [x2, tiny ? 'BRIEF' : 'SOURCE BRIEFS', cyan],
        [x3, 'REVIEW', lilac],
        [cx, tiny ? 'MERGE' : 'SYNTHESIS', gold],
      ]
    ) {
      text(l, x, 17, c, header, 'center', true, tiny && x !== cx ? (x2 - x1) * .94 : w, 600);
    }
    let accepted = 0, hold = false;
    const lights = [];
    rows.forEach((row, i) => {
      const y = top + step * i;
      const history = row.filter((e) => e.at <= t);
      const initial = history[0], f = history.length > 1 ? history.at(-1) : null;
      const filed = history.filter((e) => e.op === 'work_report').length;
      const pass = f?.outcome === 'accept';
      const queue = f?.op === 'task_dispatch';
      const retry = f && (f.dissent || f.outcome === 'reject' || (queue && filed));
      const stop = f?.outcome === 'incomplete';
      if (pass) {
        accepted++;
        lights.push(i);
      }
      if (stop) hold = true;
      if (focus === i) {
        ctx.fillStyle = accent + '20';
        ctx.fillRect(0, y - step * .46, x0, step * .92);
        line(1, y - step * .36, 1, y + step * .36, accent, 2);
      }
      const indent = tiny ? 5 : small ? 24 : 36;
      if (!tiny) {
        text(pad(i + 1), 6, y + .5, focus === i ? accent : '#819bb3', small ? 10 : 12, 'left', true);
      }
      text(
        topics[i],
        indent,
        y + .5,
        focus === i ? '#ffffff' : paper,
        tiny ? 11 : small ? 12 : Math.min(16, w * .0148),
        'left',
        false,
        x0 - indent - 5,
        focus === i ? 650 : 500,
      );
      line(x0, y, x1 - 7, y, '#503b40');
      ctx.setLineDash([2, 4]);
      line(x1 + 7, y, x2 - 7, y, f ? '#367183' : track);
      ctx.setLineDash([]);
      line(x2 + 7, y, x3 - 7, y, filed ? '#347086' : track);
      line(x3 + 7, y, x4, y, pass ? '#3e8f80' : '#473f63');
      const start = x4, end = cx - r, d = end - start;
      const curve = (p) => {
        const u = 1 - p;
        return [
          start + d * (1.5 * p * u * u + 1.8 * p * p * u + p * p * p),
          y + (cy - y) * p * p * (3 - 2 * p),
        ];
      };
      ctx.beginPath();
      ctx.moveTo(start, y);
      ctx.bezierCurveTo(start + d * .5, y, start + d * .6, cy, end, cy);
      ctx.strokeStyle = pass ? '#409885' : track;
      ctx.lineWidth = pass ? 1.3 : .92;
      ctx.stroke();
      if (pass && !reduced.matches) {
        const dt = t - f.at;
        if (dt < 1.35) dot(...curve(dt / 1.35), mint, 1.12);
        if (last && active.some((e) => e.lane === 15)) {
          dot(...curve(((t - merge) * .34 + i * .167) % 1), mint, .69);
        }
      }
      const limit = t >= quota;
      node(
        x1,
        y,
        coral,
        !initial ? '' : limit ? 'QUOTA' : 'SENT',
        limit ? 'stop' : '',
        limit ? t - quota : t - initial?.at,
      );
      // Three branches resubmitted identical briefs on their first retries.
      const sameBrief = i === 0 || i === 2 || (i === 3 && filed === 2);
      const report = filed === 1 ? 'FILED' : sameBrief ? 'RETRIED' : 'REVISED';
      node(x2, y, cyan, !f ? '' : !filed ? 'QUEUED' : report, filed ? 'pass' : '', t - f?.at);
      const status = pass ? 'PASS' : stop ? 'HOLD' : retry ? 'RETRY' : filed ? 'REVIEW' : '';
      node(
        x3,
        y,
        pass ? mint : retry || stop ? coral : lilac,
        status,
        pass ? 'pass' : stop ? 'stop' : retry ? 'retry' : '',
        t - f?.at,
      );
    });
    const dial = t < quota
      ? 'Dispatching'
      : t < chapters[1]
      ? 'Quota reached'
      : hold
      ? 'Review on hold'
      : accepted < 15
      ? 'Awaiting reviews'
      : !last
      ? 'Ready to merge'
      : last.at >= checking && (last.outcome === 'incomplete' || last.dissent)
      ? 'Objection open'
      : last.dissent || last.op === 'task_resolve'
      ? 'Revision needed'
      : t >= checking
      ? 'Checking sources'
      : 'Merging studies';
    const hue = /Quota|hold|needed|open/.test(dial) ? coral : !last ? dim : t >= checking ? cyan : gold;
    const unit = tau / 15;
    arc(cx, cy, r * .87, '#081624', 1, 0, tau, true);
    arc(cx, cy, r * .87, track);
    for (let i = 0; i < 15; i++) {
      const start = i * unit - Math.PI / 2;
      arc(
        cx,
        cy,
        r,
        lights.includes(i) ? mint : '#335267',
        tiny ? 2 : 4,
        start + .034,
        start + unit - .034,
      );
      if (!tiny) {
        for (let j = 0; j < 8; j++) {
          const a = unit * (i + j / 8);
          line(...ring(a, r * 1.09), ...ring(a, r * (j ? 1.126 : 1.168)), j ? track : dim);
        }
      }
    }
    text(
      pad(accepted),
      cx,
      cy - r * .04,
      accepted === 15 ? mint : paper,
      r * .65,
      'center',
      false,
      w,
      350,
    );
    text('OF 15', cx, cy + r * .42, dim, Math.max(7, r * .138), 'center', true);
    if (!tiny) text('ACCEPTED', cx, cy - r * .53, dim, r * .134, 'center', true);
    text(
      tiny ? accepted + ' of 15 accepted   /   ' + dial : dial,
      tiny ? w / 2 : cx,
      tiny ? h - 12 : cy + r * 1.55,
      hue,
      tiny ? 12 : Math.min(18, w * .014),
      'center',
      false,
      tiny ? w : w * .235,
      600,
    );
    if (!reduced.matches) {
      active.forEach((e) => {
        const age = t - e.at, i = e.lane;
        if (i === 15) {
          const k = events.indexOf(e);
          const radius = r * (tiny ? 1.075 + .021 * (k % 6) : 1.19 + .036 * (k % 6));
          const a = age * 1.16 + k * 1.7;
          const color = e.op === 'witness_review'
            ? lilac
            : e.op === 'task_resolve'
            ? coral
            : e.at >= checking
            ? cyan
            : gold;
          arc(cx, cy, radius, color + '55', 1.6, a - .37, a);
          dot(...ring(a + Math.PI / 2, radius), color, .98);
          if (e.op === 'work_report') {
            pulse(
              x2 + (small ? 8 : 74),
              x3 - 7,
              top + step * ((Math.floor(age * 1.4) + k * 5) % 15),
              (age * 1.4) % 1,
              color,
            );
          }
        } else if (i === -1) {
          if (e.op === 'task_create') {
            for (let j = 0; j < 4; j++) {
              pulse(
                x0,
                x1 - 5,
                top + step * ((Math.floor(age * 1.65) + j * 4) % 15),
                (.15 + age * 1.65) % 1,
                e.run === 1 ? coral : cyan,
              );
            }
          }
        } else {
          const gap = small ? 7 : Math.min(74, Math.floor(.085 * w));
          const [a, b, c] = e.run === 1
            ? [x0, x1 - 5, coral]
            : e.op === 'task_dispatch'
            ? (rows[i].some((f) => f.at < e.at && f.op === 'work_report')
              ? [x3 - 7, x2 + gap, coral]
              : [x1 + gap, x2 - 7, cyan])
            : e.op === 'work_report'
            ? [x2 + gap, x3 - 7, cyan]
            : e.op === 'witness_review'
            ? [x3 - 7, x2 + gap, lilac]
            : [x3 + gap, x4, e.outcome === 'accept' ? mint : coral];
          pulse(a, b, top + step * i, (age * .92) % 1, c);
        }
      });
    }
    return { count: live.length, accepted, dial };
  }
  return { resize, draw, chapters };
};
