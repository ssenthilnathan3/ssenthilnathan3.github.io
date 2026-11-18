export const WORLD = 4096, CELL = 128, RADIUS = 260, SIDE = WORLD / CELL;
export const CAMPS = [[1024, 2048], [3072, 2048]];
export const STAGES = [
  {camp: 0, block: 0, label: '1. Camp A'},
  {camp: 1, block: 57, label: '2. Teleport to B'},
  {camp: 0, block: 115, label: '3. Return to A'},
];
export const TARGET = 2; // A high-priority loop at the center of Camp B.

export function gridBounds(x, y) {
  const cell = p => Math.max(0, Math.min(SIDE - 1, Math.floor(p / CELL)));
  return [cell(x - RADIUS), cell(y - RADIUS), cell(x + RADIUS), cell(y + RADIUS)];
}

function better(a, b) {
  return a[0] > b[0] || (a[0] === b[0] && a[1] < b[1]);
}

// Bounded heap with the worst selected rank at the root.
function offer(heap, key, budget) {
  if (heap.length < budget) {
    let i = heap.length;
    heap.push(key);
    while (i > 0) {
      const p = (i - 1) >> 1;
      if (!better(heap[p], key)) break;
      heap[i] = heap[p]; i = p;
    }
    heap[i] = key;
  } else if (better(key, heap[0])) {
    let i = 0;
    while (2 * i + 1 < heap.length) {
      let child = 2 * i + 1;
      if (child + 1 < heap.length && better(heap[child], heap[child + 1])) child++;
      if (!better(key, heap[child])) break;
      heap[i] = heap[child]; i = child;
    }
    heap[i] = key;
  }
}

export function battlefield(n, camps = false) {
  const x = new Uint16Array(n), y = new Uint16Array(n), priority = new Uint8Array(n);
  const cells = Array.from({length: SIDE * SIDE}, () => []);
  const all = Array.from({length: n}, (_, id) => id);
  let active = all;
  let seed = 0x6d2b79f5;
  const rand = () => {
    seed ^= seed << 13; seed ^= seed >>> 17; seed ^= seed << 5;
    return seed >>> 0;
  };
  for (let id = 0; id < n; id++) {
    const px = rand(), py = rand();
    const [cx, cy] = CAMPS[id % 2 === 0 ? 1 : 0];
    const clustered = camps && id % 4 !== 0;
    x[id] = clustered ? cx + px % 385 - 192 : px % WORLD;
    y[id] = clustered ? cy + py % 385 - 192 : py % WORLD;
    priority[id] = rand() % 4;
    rand(); // Rust fixture also draws a waveform phase.
    if (camps && id === TARGET) {
      [x[id], y[id]] = CAMPS[1];
      priority[id] = 255;
    }
    cells[(y[id] >> 7) * SIDE + (x[id] >> 7)].push(id);
  }
  return {
    x, y, cells,
    resetFixed() { active = all; },
    step(mode, lx, ly, budget) {
      let examined = 0;
      const heap = [];
      const visit = id => {
        examined++;
        if (mode === 'naive') return;
        const dist2 = (x[id] - lx) ** 2 + (y[id] - ly) ** 2;
        const gain = Math.trunc(4096 * (RADIUS ** 2 - dist2) / RADIUS ** 2);
        if (gain > 0) offer(heap, [gain * (priority[id] + 1) * (id % 2 ? 1 : 8), id], budget);
      };
      if (mode === 'lazy') {
        const [left, top, right, bottom] = gridBounds(lx, ly);
        for (let row = top; row <= bottom; row++)
          for (let col = left; col <= right; col++)
            for (const id of cells[row * SIDE + col]) visit(id);
      } else {
        for (const id of mode === 'fixed' ? active : all) visit(id);
      }
      const physical = mode === 'naive' ? all : heap.map(entry => entry[1]);
      if (mode === 'fixed') active = physical;
      return {physical, examined, logical: mode === 'fixed' ? active.length : n};
    },
  };
}

// Replay earlier decisions when using a different budget or hopping steps.
// The camps are stationary between steps, so intermediate blocks cannot
// change their selections. They still advance the absolute sample clock.
export function compare(model, stage, budget) {
  model.resetFixed();
  let fixed;
  for (let i = 0; i <= stage; i++) {
    fixed = model.step('fixed', ...CAMPS[STAGES[i].camp], budget);
  }
  const position = CAMPS[STAGES[stage].camp];
  return {
    fixed,
    eager: model.step('eager', ...position, budget),
    lazy: model.step('lazy', ...position, budget),
    cursor: (STAGES[stage].block * 256) % 2048,
  };
}
