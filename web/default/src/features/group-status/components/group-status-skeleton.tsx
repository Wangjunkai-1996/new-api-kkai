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

import { Skeleton } from '@/components/ui/skeleton'

export function GroupStatusSkeleton() {
  return (
    <div className='gs-grid' aria-hidden='true'>
      {Array.from({ length: 6 }, (_, index) => (
        <div
          key={index}
          className='space-y-4 rounded-lg border border-(--gs-hair) bg-(--gs-paper) p-3'
        >
          <Skeleton className='h-5 w-3/4' />
          <Skeleton className='h-9 w-full' />
          <Skeleton className='h-4 w-2/3' />
          <Skeleton className='h-4 w-full' />
        </div>
      ))}
    </div>
  )
}
