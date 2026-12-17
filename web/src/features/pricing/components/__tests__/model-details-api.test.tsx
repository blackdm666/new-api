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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'

import type { PricingModel } from '../../types'
import { ModelDetailsApi } from '../model-details-api'

const client = new QueryClient({
  defaultOptions: { queries: { enabled: false } },
})

const endpointMap = {
  openai: { path: '/v1/chat/completions', method: 'POST' },
  'audio-generation': { path: '/v1/audio/generations', method: 'POST' },
}

function renderApi(endpointTypes: string[]) {
  const model: PricingModel = {
    id: 1,
    model_name: 'doubao-seed-audio-1.5',
    quota_type: 0,
    model_ratio: 1,
    completion_ratio: 1,
    enable_groups: ['default'],
    supported_endpoint_types: endpointTypes,
  }
  return render(
    <QueryClientProvider client={client}>
      <ModelDetailsApi model={model} endpointMap={endpointMap} />
    </QueryClientProvider>
  )
}

afterEach(() => {
  cleanup()
  client.clear()
})

describe('model API tab for an audio generation model', () => {
  it.each([
    ['cURL', 'bash', 'curl '],
    ['Python', 'python', 'import requests'],
    ['TypeScript', 'typescript', 'await fetch('],
    ['JavaScript', 'javascript', 'await fetch('],
  ])('shows an audio request in the %s sample', (tab, language, opening) => {
    renderApi(['audio-generation'])
    fireEvent.click(screen.getByRole('tab', { name: tab }))

    const code = screen.getByRole('textbox', { name: language }).textContent
    expect(code).toContain(opening)
    expect(code).toContain('/v1/audio/generations')
    expect(code).toContain('"model": "doubao-seed-audio-1.5"')
    expect(code).toContain('"output_format": "mp3"')
    expect(code).not.toContain('"messages"')
  })

  it('hides the chat parameter table unless the model also serves chat', () => {
    renderApi(['audio-generation'])
    expect(screen.queryByText('temperature')).toBeNull()
    cleanup()

    renderApi(['openai', 'audio-generation'])
    expect(screen.queryByText('temperature')).not.toBeNull()
  })
})
