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
import { create } from 'zustand'
import { persist } from 'zustand/middleware'

import { useMediaQuery } from '@/hooks/use-media-query'

type Preferences = {
  amountsHidden: boolean
  lessMotion: boolean
  toggleAmounts: () => void
  setLessMotion: (value: boolean) => void
}

// Only display choices belong here. Never persist a receipt or a session ID.
const usePreferences = create<Preferences>()(
  persist(
    (set) => ({
      amountsHidden: false,
      lessMotion: false,
      toggleAmounts: () =>
        set((state) => ({ amountsHidden: !state.amountsHidden })),
      setLessMotion: (lessMotion) => set({ lessMotion }),
    }),
    { name: 'kkai-quality-display' }
  )
)

export function useReceiptPreferences() {
  const preferences = usePreferences()
  const systemReduced = useMediaQuery('(prefers-reduced-motion: reduce)')
  return {
    ...preferences,
    systemReduced,
    reduceMotion: systemReduced || preferences.lessMotion,
  }
}
export function useAmountsHidden() {
  return usePreferences((state) => state.amountsHidden)
}
