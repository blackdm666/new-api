/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { describe, expect, test } from 'vitest'

import { formatModelName } from '../format'
import {
  getResponseModelObservation,
  isResponseModelMismatch,
  type ResponseModelObservation,
} from '../response-model'

function observation(
  returned: string,
  overrides: Partial<ResponseModelObservation> = {}
): ResponseModelObservation {
  return {
    requested_model: 'requested',
    upstream_model: 'mapped',
    returned_model: returned,
    ...overrides,
  }
}

describe('isResponseModelMismatch', () => {
  test.each([
    ['requested', 'exact requested model'],
    ['mapped', 'exact upstream model'],
    ['Requested', 'case-only difference'],
    ['requested-2026-09-01', 'dated variant of the requested model'],
    ['mapped-2026-09-01', 'dated variant of the upstream model'],
    ['deepseek/requested', 'provider path in front of the requested model'],
    ['vendor/MAPPED', 'provider path with a case-only difference'],
    ['accounts/vendor/models/requested', 'nested provider path'],
  ])('treats %s as compatible (%s)', (returned) => {
    expect(isResponseModelMismatch(observation(returned))).toBe(false)
  })

  test.each([
    ['other', 'different model'],
    ['request', 'shorter name that the expected model extends'],
    ['vendor/other', 'different model behind a provider path'],
    ['vendor/request', 'provider path with a shorter name'],
    ['vendor/', 'provider path with no model segment'],
    ['vendor', 'provider segment alone'],
  ])('flags %s as a mismatch (%s)', (returned) => {
    expect(isResponseModelMismatch(observation(returned))).toBe(true)
  })

  test('compares against provider-qualified requested and upstream names as written', () => {
    expect(
      isResponseModelMismatch(
        observation('vendor/requested-2026-09-01', {
          requested_model: 'vendor/requested',
        })
      )
    ).toBe(false)
    expect(
      isResponseModelMismatch(
        observation('vendor/other', { requested_model: 'vendor/requested' })
      )
    ).toBe(true)
  })

  test('empty expected names never match', () => {
    expect(
      isResponseModelMismatch(
        observation('other', { requested_model: '', upstream_model: '' })
      )
    ).toBe(true)
  })

  test('returns false without an observation or a returned model', () => {
    expect(isResponseModelMismatch(undefined)).toBe(false)
    expect(isResponseModelMismatch(observation(''))).toBe(false)
  })
})

describe('getResponseModelObservation', () => {
  const stored = observation('mapped-2026-09-01')

  test('reads the admin-only location the backend writes to', () => {
    expect(
      getResponseModelObservation({ admin_info: { response_model: stored } })
    ).toEqual(stored)
  })

  test('still reads legacy rows that carry it at the top level', () => {
    expect(getResponseModelObservation({ response_model: stored })).toEqual(
      stored
    )
  })

  test('prefers the admin-only location when both are present', () => {
    const legacy = observation('other')
    expect(
      getResponseModelObservation({
        admin_info: { response_model: stored },
        response_model: legacy,
      })
    ).toEqual(stored)
  })

  test.each([
    ['null payload', null],
    ['undefined payload', undefined],
    ['payload without the observation', { admin_info: {} }],
    ['user projection with admin_info stripped', { is_model_mapped: true }],
  ])('returns undefined for %s', (_name, other) => {
    expect(getResponseModelObservation(other)).toBeUndefined()
  })
})

describe('formatModelName', () => {
  // The usage-log table and the mobile card take the observation from here, so
  // a log as the admin API returns it must surface the response model.
  test('exposes the observation stored under admin_info', () => {
    const stored = observation('gpt-6.1-sol', {
      requested_model: 'gpt-6-sol',
      upstream_model: 'gpt-6-sol',
    })
    const info = formatModelName({
      model_name: 'gpt-6-sol',
      other: JSON.stringify({
        admin_info: { response_model: stored, use_channel: [9] },
      }),
    } as Parameters<typeof formatModelName>[0])

    expect(info.responseModel).toEqual(stored)
    expect(isResponseModelMismatch(info.responseModel)).toBe(true)
  })

  test('has no observation in a user projection of the same log', () => {
    const info = formatModelName({
      model_name: 'gpt-6-sol',
      other: JSON.stringify({ frt: 1200 }),
    } as Parameters<typeof formatModelName>[0])

    expect(info.responseModel).toBeUndefined()
  })
})
