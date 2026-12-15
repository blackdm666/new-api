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
import { render, screen } from '@testing-library/react'
import type { ReactNode } from 'react'
import { describe, expect, test, vi } from 'vitest'

import { usageLogSchema } from '../../data/schema'
import { DetailsDialog } from '../dialogs/details-dialog'

vi.mock('@/components/dialog', () => ({
  Dialog: ({ children }: { children: ReactNode }) => <div>{children}</div>,
}))

vi.mock('@/features/pricing/components/dynamic-pricing-breakdown', () => ({
  DynamicPricingBreakdown: () => (
    <div data-testid='dynamic-pricing-breakdown' />
  ),
}))

vi.mock('@/features/pricing/hooks/use-pricing-data', () => ({
  usePricingData: () => ({ models: [] }),
}))

function renderDetails(other: Record<string, unknown>) {
  const log = usageLogSchema.parse({
    id: 1,
    user_id: 1,
    created_at: 1,
    type: 2,
    content: '',
    model_name: 'gpt-6-sol',
    other: JSON.stringify(other),
  })
  render(
    <DetailsDialog log={log} isAdmin open onOpenChange={() => undefined} />
  )
}

// 88API: the backend nests the response-model observation under admin_info so
// user logs never carry the provider's model name. The dialog must still show
// it to admins, with the copy buttons, instead of the plain mapping rows.
describe('usage log details: response model', () => {
  test('shows the observation the admin API nests under admin_info', () => {
    renderDetails({
      admin_info: {
        response_model: {
          requested_model: 'gpt-6-sol',
          upstream_model: 'gpt-6-sol-mapped',
          returned_model: 'gpt-6.1-sol',
        },
      },
      is_model_mapped: true,
      upstream_model_name: 'gpt-6-sol-mapped',
    })

    expect(screen.getByText('gpt-6.1-sol')).toBeInTheDocument()
    expect(screen.getByText('gpt-6-sol-mapped')).toBeInTheDocument()
    for (const field of ['Request Model', 'Upstream Model', 'Response Model']) {
      expect(
        screen.getByRole('button', { name: `Copy ${field}` })
      ).toBeInTheDocument()
    }
    expect(screen.queryByText('Model Mapping')).not.toBeInTheDocument()
  })

  test('keeps the model mapping rows for logs without an observation', () => {
    renderDetails({
      is_model_mapped: true,
      upstream_model_name: 'gpt-6-sol-mapped',
    })

    expect(screen.getByText('Model Mapping')).toBeInTheDocument()
    expect(screen.getByText('gpt-6-sol-mapped')).toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Copy Response Model' })
    ).not.toBeInTheDocument()
  })
})
