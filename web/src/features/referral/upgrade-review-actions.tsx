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
import { Check, EyeOff } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'

/**
 * Row actions of the promoter upgrade queue: upgrade the promoter, or set
 * them aside without upgrading.
 */
export function UpgradeReviewActions(props: {
  upgrading: boolean
  disabled: boolean
  onApprove: () => void
  onIgnore: () => void
}) {
  const { t } = useTranslation()
  return (
    <div className='flex justify-end gap-2'>
      <Button size='sm' disabled={props.disabled} onClick={props.onApprove}>
        <Check className='size-4' />
        {props.upgrading ? t('Upgrading') : t('Approve upgrade')}
      </Button>
      <Button
        size='sm'
        variant='outline'
        disabled={props.disabled}
        onClick={props.onIgnore}
      >
        <EyeOff className='size-4' />
        {t('Ignore')}
      </Button>
    </div>
  )
}
