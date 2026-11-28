import { describe, expect, it, test } from 'vitest';
import { add } from './calc';

describe('add', () => {
  test('adds two numbers', () => {
    expect(add(1, 2)).toBe(3);
  });

  it('fails on purpose', () => {
    expect(add(2, 2)).toBe(5);
  });
});
