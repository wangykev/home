import { test } from 'node:test';
import assert from 'node:assert/strict';
import { welcomeText, flapName, WALL_COLS } from '../src/wall.js';

const shows = (typed, ...lines) => assert.equal(welcomeText([].concat(typed)), lines.join('\n'));

test('one person', () => {
  shows('Alex', 'WELCOME ALEX');
  shows('Jennifer', 'WELCOME JENNIFER');
  shows('Alexandra', 'WELCOME', 'ALEXANDRA');
  shows('Alex Smith', 'WELCOME', 'ALEX SMITH');
  shows('Christopher Montgomery', 'WELCOME', 'CHRISTOPHER', 'MONTGOMERY');
  shows('Maria Fernanda Gonzalez Rodriguez', 'WELCOME', 'MARIA RODRIGUEZ');
  shows('Wolfeschlegelsteinhausen', 'WELCOME', 'WOLFESCHLEGELST.');
});

test('several people, typed together or checked in separately', () => {
  shows('Al & Jo', 'WELCOME AL & JO');
  shows('alex and sam', 'WELCOME', 'ALEX & SAM');
  shows(['Alex', 'Sam', 'alex'], 'WELCOME', 'ALEX & SAM');
  shows('Alex, Sam, Jordan', 'WELCOME', 'ALEX, SAM', '& JORDAN');
  shows('Christopher Montgomery & Alexandra Papadopoulos', 'WELCOME', 'CHRISTOPHER', '& ALEXANDRA');
  shows('Dr. Jane Montgomery, The Papadopouloses', 'WELCOME', 'JANE', '& PAPADOPOULOSES');
  shows('Jane, Wolfeschlegelsteinhausen', 'WELCOME', 'JANE', '& WOLFESCHLEGEL.');
});

test('too many people get a count', () => {
  shows('Alex, Sam, Jordan, Taylor, Morgan, Casey', 'WELCOME', 'ALEX, SAM,', 'JORDAN & 3 MORE');
  shows('Christopher, Alexandra, Maximilian', 'WELCOME', 'CHRISTOPHER', '& 2 MORE');
});

test('only characters on the flaps', () => {
  assert.equal(flapName('José O’Brien-Søren'), "JOSE O'BRIEN-SOREN");
  assert.equal(flapName('Strauß 🎉'), 'STRAUSS');
  shows('李雷', 'WELCOME!');
  shows('李雷, Sam', 'WELCOME SAM');
});

test('anything typed fits the wall', () => {
  const bits = ['Al', 'Christopher', 'Wolfeschlegelsteinhausen', 'Mary Jane', 'é', '李', "O'", '-', 'The', 'Dr. '];
  const joins = [' ', ', ', ' & ', ''];
  let seed = 7;
  const rnd = (n) => (seed = (seed * 48271) % 2147483647) % n;
  for (let i = 0; i < 20000; i++) {
    let s = '';
    for (let n = 1 + rnd(12); n > 0; n--) s += bits[rnd(bits.length)] + joins[rnd(joins.length)];
    const lines = welcomeText([s]).split('\n');
    assert.ok(lines.length <= 3 && lines.every((l) => l.length <= WALL_COLS), `${s} -> ${lines.join('/')}`);
    assert.match(lines.join(''), /^[A-Z0-9 '.,&!-]+$/);
  }
});
