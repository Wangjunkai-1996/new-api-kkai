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
import { Badge } from '@/components/ui/badge'
import { cn } from '@/lib/utils'

const effortColors = new Map([
  ['minimal', 'text-teal-800 dark:text-teal-200'],
  ['low', 'text-sky-800 dark:text-sky-200'],
  ['medium', 'text-indigo-800 dark:text-indigo-200'],
  ['high', 'text-violet-800 dark:text-violet-200'],
  ['xhigh', 'text-fuchsia-800 dark:text-fuchsia-200'],
  ['max', 'text-amber-800 dark:text-amber-200'],
  ['ultra', 'text-pink-800 dark:text-pink-200'],
  ['persistent', 'text-emerald-800 dark:text-emerald-200'],
])

export function ReasoningEffortBadge({ effort }: { effort?: string }) {
  const label = typeof effort === 'string' ? effort.trim() : ''
  if (!label) return <span className='text-muted-foreground'>—</span>

  return (
    <Badge
      variant='outline'
      title={label}
      className={cn(
        'max-w-full border-current/15 bg-current/6 dark:bg-current/10',
        effortColors.get(label.toLowerCase()) ??
          'text-slate-700 dark:text-slate-300'
      )}
    >
      <span className='truncate uppercase'>{label}</span>
    </Badge>
  )
}
