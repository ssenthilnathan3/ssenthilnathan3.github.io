import {battlefield, compare, STAGES, TARGET} from './scheduler.mjs';

const number = new Intl.NumberFormat('en');
const messages = [
  [
    'Generator B is too far away, so the game drops its sound.',
    'The game saves when Generator B started. It doesn’t play its audio yet.',
  ],
  [
    'Nothing to hear. The game threw away Generator B’s sound back at Camp A.',
    'The hum picks up where it would be if Generator B had been running the whole time. It doesn’t start over.',
  ],
  [
    'Camp A is quiet now, too. The game dropped Generator A’s sound when you left.',
    'Generator A’s hum is still there when you get back.',
  ],
];

for (const lab of document.querySelectorAll('[data-sonic-lab]')) {
  const $ = selector => lab.querySelector(selector);
  const count = $('[data-count]'), budget = $('[data-budget]');
  const details = $('.sonic-details'), move = $('[data-move]');
  let stage = 0, model, population;

  function updateDetails() {
    if (!details.open) return;
    if (population !== Number(count.value)) {
      population = Number(count.value);
      model = battlefield(population, true);
    }
    const result = compare(model, stage, Number(budget.value));
    const rows = Object.entries({fixed: 'Fixed pool', eager: 'Eager virtual', lazy: 'Lazy virtual'}).map(([mode, name]) => {
      const {physical, logical, examined} = result[mode];
      const row = document.createElement('tr');
      const label = document.createElement('th');
      label.scope = 'row';
      label.textContent = name;
      row.append(label);
      for (const value of [physical.length, logical - physical.length, population - logical, examined]) {
        const cell = row.insertCell();
        cell.textContent = number.format(value);
      }
      return row;
    });
    $('tbody').replaceChildren(...rows);
    const block = STAGES[stage].block;
    const phase = result.lazy.physical.includes(TARGET)
      ? ` Generator B joins at frame ${result.cursor} of its 2,048-frame loop.`
      : '';
    $('[data-clock]').textContent = `Block ${block} · ${(block * 256 / 48).toFixed(1)} ms from the start.${phase}`;
  }

  function render() {
    for (const camp of ['a', 'b']) {
      const atCamp = camp === (stage === 1 ? 'b' : 'a');
      const tile = $(`[data-camp="${camp}"]`);
      tile.toggleAttribute('data-current', atCamp);
      tile.querySelector('.sonic-here').hidden = !atCamp;
    }
    $('[data-fixed]').textContent = messages[stage][0];
    $('[data-virtual]').textContent = messages[stage][1];
    $('[data-fixed-result]').textContent = stage === 0 ? 'Sound discarded' : 'Silence';
    $('[data-virtual-result]').textContent = stage === 0 ? 'Sound kept for later' : 'Hum continues';
    move.textContent = ['Go to Camp B', 'Go back to Camp A', 'Start over'][stage];
    updateDetails();
  }

  move.addEventListener('click', () => { stage = (stage + 1) % STAGES.length; render(); });
  $('[data-reset]').addEventListener('click', () => { stage = 0; render(); });
  count.addEventListener('change', updateDetails);
  budget.addEventListener('change', updateDetails);
  details.addEventListener('toggle', updateDetails);
  $('.sonic-actions').hidden = false;
  details.hidden = false;
  render();
}
