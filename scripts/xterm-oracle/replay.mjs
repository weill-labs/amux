// Replays amux client frames into xterm.js, the terminal emulator inside
// VS Code, and checks the screen they leave.
//
// usage: node replay.mjs trace.json
//
// The trace (written by TestXtermOracle in internal/client) holds scenarios.
// Each is a list of steps:
//   write  - bytes the client wrote to its terminal
//   resize - the terminal changed size
//   check  - the client had nothing left to draw: the screen must match
//            `want`, the full render (clear, then every cell) written into a
//            fresh terminal, cell for cell, and `text`, amux's own model of
//            the screen
//   exit   - the client exited: the normal screen must be back and must
//            scroll as a whole (no scroll region left behind)
//
// Prints one line per failure and exits 1 if there were any.

import { readFileSync } from 'node:fs';
import xtermHeadless from '@xterm/headless';
import unicode11 from '@xterm/addon-unicode11';

const { Terminal } = xtermHeadless;
const { Unicode11Addon } = unicode11;

function newTerminal(cols, rows) {
  // VS Code's integrated terminal loads the Unicode 11 widths, so emoji
  // are two columns wide as amux expects.
  const term = new Terminal({ cols, rows, allowProposedApi: true, scrollback: 1000 });
  term.loadAddon(new Unicode11Addon());
  term.unicode.activeVersion = '11';
  return term;
}

function write(term, data) {
  return new Promise((resolve) => term.write(data, resolve));
}

function cellAttrs(cell) {
  const blank = cell.getChars() === '' || cell.getChars() === ' ';
  const visibleFg = !blank || cell.isUnderline() || cell.isInverse() || cell.isStrikethrough();
  return {
    chars: cell.getChars() || ' ',
    width: cell.getWidth(),
    bg: `${cell.getBgColorMode()}:${cell.getBgColor()}`,
    inverse: cell.isInverse(),
    // A blank cell's foreground and text attributes do not show.
    fg: visibleFg ? `${cell.getFgColorMode()}:${cell.getFgColor()}` : '',
    attrs: visibleFg
      ? [cell.isBold(), cell.isItalic(), cell.isDim(), cell.isUnderline(), cell.isStrikethrough(), cell.isOverline(), cell.isBlink(), cell.isInvisible()]
          .map((b) => (b ? 1 : 0))
          .join('')
      : '',
  };
}

function screenText(term) {
  const buf = term.buffer.active;
  const lines = [];
  for (let y = 0; y < term.rows; y++) {
    const line = buf.getLine(buf.viewportY + y);
    let s = '';
    for (let x = 0; x < term.cols; x++) {
      const cell = line.getCell(x);
      if (cell.getWidth() === 0) continue;
      s += cell.getChars() || ' ';
    }
    lines.push(s);
  }
  return lines.join('\n') + '\n';
}

function screenDifference(got, want) {
  const diffs = [];
  if (got.cols !== want.cols || got.rows !== want.rows) {
    return [`size: got ${got.cols}x${got.rows}, want ${want.cols}x${want.rows}`];
  }
  const gb = got.buffer.active;
  const wb = want.buffer.active;
  if (gb.type !== wb.type) diffs.push(`buffer: got ${gb.type}, want ${wb.type}`);
  for (let y = 0; y < got.rows && diffs.length < 5; y++) {
    const gl = gb.getLine(gb.viewportY + y);
    const wl = wb.getLine(wb.viewportY + y);
    for (let x = 0; x < got.cols && diffs.length < 5; x++) {
      const g = JSON.stringify(cellAttrs(gl.getCell(x)));
      const w = JSON.stringify(cellAttrs(wl.getCell(x)));
      if (g !== w) diffs.push(`cell (${x},${y}): got ${g}, want ${w}`);
    }
  }
  if (gb.cursorX !== wb.cursorX || gb.cursorY !== wb.cursorY) {
    diffs.push(`cursor: got (${gb.cursorX},${gb.cursorY}), want (${wb.cursorX},${wb.cursorY})`);
  }
  return diffs;
}

function firstTextDifference(got, want) {
  const g = got.split('\n');
  const w = want.split('\n');
  for (let y = 0; y < Math.max(g.length, w.length); y++) {
    if (g[y] !== w[y]) return `row ${y}: xterm.js ${JSON.stringify(g[y])}, amux ${JSON.stringify(w[y])}`;
  }
  return '';
}

async function checkExit(term) {
  const failures = [];
  if (term.buffer.active.type !== 'normal') failures.push(`buffer after exit: ${term.buffer.active.type}, want normal`);
  // With no scroll region left behind, numbered lines scroll the whole
  // screen: the bottom rows hold the last numbers, in order.
  const n = term.rows + 5;
  let lines = '';
  for (let i = 1; i <= n; i++) lines += (i > 1 ? '\r\n' : '') + `line-${i}`;
  await write(term, lines);
  const rows = screenText(term).split('\n');
  for (let y = 0; y < term.rows; y++) {
    const want = `line-${n - term.rows + 1 + y}`;
    if (rows[y].trimEnd() !== want) {
      failures.push(`row ${y} after exit: ${JSON.stringify(rows[y].trimEnd())}, want ${JSON.stringify(want)}`);
      break;
    }
  }
  return failures;
}

async function runScenario(sc) {
  const failures = [];
  const term = newTerminal(sc.width, sc.height);
  let checks = 0;
  for (const step of sc.steps) {
    switch (step.op) {
      case 'write':
        await write(term, step.data);
        break;
      case 'resize':
        term.resize(step.width, step.height);
        break;
      case 'check': {
        checks++;
        const want = newTerminal(term.cols, term.rows);
        await write(want, step.want);
        for (const d of screenDifference(term, want)) failures.push(`${step.label}: ${d}`);
        const textDiff = firstTextDifference(screenText(term), step.text);
        if (textDiff) failures.push(`${step.label}: text differs from amux's model: ${textDiff}`);
        want.dispose();
        break;
      }
      case 'exit':
        for (const d of await checkExit(term)) failures.push(`${step.label}: ${d}`);
        break;
      default:
        failures.push(`unknown step ${step.op}`);
    }
    if (failures.length >= 5) break;
  }
  term.dispose();
  return { failures, checks };
}

const scenarios = JSON.parse(readFileSync(process.argv[2], 'utf8'));
let failed = 0;
for (const sc of scenarios) {
  const { failures, checks } = await runScenario(sc);
  if (failures.length) {
    failed++;
    console.log(`FAIL ${sc.name}`);
    for (const f of failures) console.log(`  ${f}`);
  } else {
    console.log(`ok   ${sc.name} (${checks} screens)`);
  }
}
process.exit(failed ? 1 : 0);
