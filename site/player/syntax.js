'use strict';

const FariSyntax = (() => {
  const keywords = new Set(`fari input if else end expect repeat for in last break remember recalled
    memory sensory codec gorilla retain persist page serve spawn as pool threads when receives reply send to
    await within index count all any replied members confident supervisor under restarts pause resume migrate
    observation previous
    decision fail grant deny because unless defer escalate match set phrases contains starts ends
    empty and or not true false none lower trim plus minus times percent divided of min max between
    recourse prefer over best by highest lowest tiebreak lexical quorum majority unanimous veto abstain tally
    refrain encore rest first after depth return export application pure fn let record choice profile then`.split(/\s+/));
  const pattern = /"[^"]*"?|#.*|<(?:[0-5]\d|6[0-3])>|<[a-z]+>|[$@][a-z]\w*|\/[\w/-]+|[a-zA-Z_]\w*|\d+(?:\.\d+)?[a-zA-Z%]*|->|[=<>!|]+/g;
  function tokenType(token) {
    if (keywords.has(token)) return 'keyword';
    if (token.startsWith('#')) return 'comment';
    if (/^["/]/.test(token)) return 'string';
    if (/^<\d/.test(token)) return 'symbol';
    if (/^<[a-z]/.test(token)) return 'kind';
    if (/^[$@]/.test(token)) return 'reference';
    if (/^\d/.test(token)) return 'number';
    if (/^[ab]$/.test(token)) return 'voice';
    if (/^[-=<>!|]/.test(token)) return 'operator';
  }

  function line(text) {
    const row = document.createElement('span');
    row.className = 'row';
    let at = 0;
    for (const match of text.matchAll(pattern)) {
      const type = tokenType(match[0]);
      if (!type) continue;
      if (at < match.index) row.append(text.slice(at, match.index));
      const token = document.createElement('span');
      token.className = type;
      token.textContent = match[0];
      row.append(token);
      at = match.index + match[0].length;
    }
    if (at < text.length) row.append(text.slice(at));
    return row;
  }
  function bounds(row, col, width) {
    const range = document.createRange();
    if (!row.firstChild) return range.getBoundingClientRect();
    function endpoint(offset) {
      let remaining = Math.max(0, offset);
      for (const child of row.childNodes) {
        const text = child.firstChild || child;
        if (remaining <= text.length || !child.nextSibling)
          return [text, Math.min(remaining, text.length)];
        remaining -= text.length;
      }
    }
    range.setStart(...endpoint(col));
    range.setEnd(...endpoint(col + width));
    return range.getBoundingClientRect();
  }
  return { line, bounds };
})();
