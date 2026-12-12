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

import { Plus, Trash2 } from 'lucide-react'
import { useId } from 'react'
import { useTranslation } from 'react-i18next'

import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'

import { SettingsSwitchField } from '../components/settings-form-layout'
import {
  getMissingBonusTiers,
  isAlipayBonusTierAmount,
  parseAlipayBonusOption,
  validateAlipayBonusDraft,
  type AlipayBonusDraft,
} from './alipay-bonus-config'

type AlipayBonusEditorProps = {
  raw?: string
  invalid?: boolean
  isLoading: boolean
  isSaving: boolean
  canEdit: boolean
  draft: AlipayBonusDraft | null
  amountOptions: string
  savedDiscounts?: string
  onChange: (draft: AlipayBonusDraft) => void
  onRetry: () => void
}

export function AlipayBonusEditor({
  raw,
  invalid,
  isLoading,
  isSaving,
  canEdit,
  draft,
  amountOptions,
  savedDiscounts,
  onChange,
  onRetry,
}: AlipayBonusEditorProps) {
  const { t } = useTranslation()
  const id = useId()
  const saved = invalid ? null : parseAlipayBonusOption(raw)
  const values = draft ?? saved ?? { enabled: false, rows: [] }
  const { errors, emptyEnabled } = validateAlipayBonusDraft(values)
  const missingTiers =
    saved || draft ? getMissingBonusTiers(savedDiscounts, values.rows) : []
  let presets = new Set<string>()
  try {
    const parsed: unknown = JSON.parse(amountOptions)
    if (Array.isArray(parsed)) presets = new Set(parsed.map(String))
  } catch {
    // The presets field handles its own validation.
  }

  return (
    <section aria-labelledby={id} className='space-y-4 border-t pt-4'>
      <div className='space-y-1'>
        <h3 id={id} className='text-lg font-medium'>
          {t('Alipay top-up bonus')}
        </h3>
        <p className='text-muted-foreground text-sm'>
          {t(
            'Main-site Alipay top-ups use the regular price when enabled. An exact match with a tier earns bonus credits.'
          )}
        </p>
        <p className='text-muted-foreground text-sm'>
          {t(
            'With 1 USD of base credit priced at ¥1, a 2% bonus on the 100 tier gives 102 USD for ¥100.00.'
          )}
        </p>
      </div>
      {isLoading && raw === undefined && (
        <p role='status' className='text-muted-foreground text-sm'>
          {t('Loading...')}
        </p>
      )}
      {!isLoading && raw === undefined && (
        <div className='flex flex-wrap items-center gap-3'>
          <p role='status' className='text-muted-foreground text-sm'>
            {t('Alipay bonus settings are unavailable. Refresh to try again.')}
          </p>
          <Button
            type='button'
            variant='outline'
            size='sm'
            onClick={onRetry}
            disabled={isSaving}
          >
            {t('Retry')}
          </Button>
        </div>
      )}
      {raw !== undefined && (
        <fieldset
          disabled={!canEdit || isLoading || isSaving}
          className='min-w-0 space-y-3'
        >
          {!saved && !draft && (
            <Alert variant='destructive'>
              <AlertDescription>
                {t(
                  'The saved Alipay bonus settings are invalid. Enter a new configuration to replace them.'
                )}
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  onClick={() => onChange(values)}
                >
                  {t('Replace invalid settings')}
                </Button>
              </AlertDescription>
            </Alert>
          )}
          <SettingsSwitchField
            controlId={`${id}-enabled`}
            checked={values.enabled}
            onCheckedChange={(enabled) => onChange({ ...values, enabled })}
            label={t('Enable Alipay top-up bonus')}
          />
          {missingTiers.length > 0 && (
            <Button
              type='button'
              variant='outline'
              size='sm'
              className='h-auto py-1.5 text-left whitespace-normal'
              onClick={() =>
                onChange({
                  ...values,
                  rows: [
                    ...values.rows,
                    ...missingTiers.map((tier) => ({
                      ...tier,
                      id: crypto.randomUUID(),
                    })),
                  ],
                })
              }
            >
              {t('Import missing tiers from saved discounts')}
            </Button>
          )}
          {values.rows.map((row, index) => {
            const rowId = `${id}-${row.id}`
            const { amount: amountError, percent: percentError } = errors[index]
            const customAmount =
              isAlipayBonusTierAmount(row.amount) && !presets.has(row.amount)
            const updateRow = (field: 'amount' | 'percent', value: string) =>
              onChange({
                ...values,
                rows: values.rows.map((item) =>
                  item.id === row.id ? { ...item, [field]: value } : item
                ),
              })
            return (
              <div
                key={row.id}
                role='group'
                aria-label={t('Bonus tier {{number}}', { number: index + 1 })}
                className='grid gap-3 rounded-lg border p-3 sm:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto] sm:items-start'
              >
                <div className='min-w-0 space-y-1.5'>
                  <Label htmlFor={`${rowId}-amount`}>
                    {t('Base credit amount')}
                  </Label>
                  <Input
                    id={`${rowId}-amount`}
                    inputMode='numeric'
                    value={row.amount}
                    onChange={(event) =>
                      updateRow('amount', event.target.value)
                    }
                    aria-invalid={!!amountError}
                    aria-describedby={
                      amountError || customAmount
                        ? `${rowId}-amount-hint`
                        : undefined
                    }
                  />
                  {amountError || customAmount ? (
                    <p
                      id={`${rowId}-amount-hint`}
                      className={
                        amountError
                          ? 'text-destructive text-xs'
                          : 'text-muted-foreground text-xs'
                      }
                    >
                      {amountError
                        ? t(amountError)
                        : t('Available through a custom amount.')}
                    </p>
                  ) : null}
                </div>
                <div className='min-w-0 space-y-1.5'>
                  <Label htmlFor={`${rowId}-percent`}>
                    {t('Bonus rate (%)')}
                  </Label>
                  <Input
                    id={`${rowId}-percent`}
                    inputMode='decimal'
                    value={row.percent}
                    onChange={(event) =>
                      updateRow('percent', event.target.value)
                    }
                    aria-invalid={!!percentError}
                    aria-describedby={
                      percentError ? `${rowId}-percent-error` : undefined
                    }
                  />
                  {percentError && (
                    <p
                      id={`${rowId}-percent-error`}
                      className='text-destructive text-xs'
                    >
                      {t(percentError)}
                    </p>
                  )}
                </div>
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  className='justify-self-start sm:mt-5'
                  onClick={() =>
                    onChange({
                      ...values,
                      rows: values.rows.filter((item) => item.id !== row.id),
                    })
                  }
                >
                  <Trash2 data-icon='inline-start' />
                  {t('Remove tier')}
                </Button>
              </div>
            )
          })}
          {emptyEnabled && (
            <p className='text-destructive text-sm'>
              {t('Add at least one tier to enable the Alipay bonus.')}
            </p>
          )}
          <Button
            type='button'
            variant='outline'
            size='sm'
            onClick={() =>
              onChange({
                ...values,
                rows: [
                  ...values.rows,
                  { id: crypto.randomUUID(), amount: '', percent: '' },
                ],
              })
            }
          >
            <Plus data-icon='inline-start' />
            {t('Add tier')}
          </Button>
        </fieldset>
      )}
    </section>
  )
}
