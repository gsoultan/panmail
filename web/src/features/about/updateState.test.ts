import { describe, expect, test } from 'bun:test';
import { create } from '@bufbuild/protobuf';
import { InstallMethod, UpdateInfoSchema, UpdateProgressSchema, UpdateState } from '../../api/panmail/v1/system_pb';
import { consoleIsStale, installMethodLabel, updateInProgress, updateStateLabel } from './updateState';

const withState = (state: UpdateState) =>
  create(UpdateInfoSchema, { progress: create(UpdateProgressSchema, { state }) });

describe('updateInProgress', () => {
  test('is true only while the update service is working', () => {
    for (const s of [UpdateState.REQUESTED, UpdateState.DOWNLOADING, UpdateState.INSTALLING, UpdateState.RESTARTING]) {
      expect(updateInProgress(withState(s))).toBe(true);
    }
    for (const s of [UpdateState.IDLE, UpdateState.SUCCEEDED, UpdateState.FAILED, UpdateState.ROLLED_BACK]) {
      expect(updateInProgress(withState(s))).toBe(false);
    }
    expect(updateInProgress(undefined)).toBe(false);
  });
});

describe('labels', () => {
  test('every state that is shown has words', () => {
    expect(updateStateLabel(UpdateState.ROLLED_BACK)).toBe('Rolled back');
    expect(updateStateLabel(UpdateState.IDLE)).toBe('');
    expect(installMethodLabel(InstallMethod.DEB)).toContain('.deb');
    expect(installMethodLabel(undefined)).toBe('Unknown');
  });
});

describe('consoleIsStale', () => {
  test('compares without the leading v', () => {
    expect(consoleIsStale('2.2.6', 'v2.2.6')).toBe(false);
    expect(consoleIsStale('2.2.6', '2.2.7')).toBe(true);
    expect(consoleIsStale(undefined, '2.2.7')).toBe(false);
    expect(consoleIsStale('2.2.6', undefined)).toBe(false);
    expect(consoleIsStale('42ceb05-dirty', '2.2.5')).toBe(false);
  });
});
