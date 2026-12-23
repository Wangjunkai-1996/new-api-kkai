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
import { useState } from 'react'

import { useAuthStore } from '@/stores/auth-store'

export function useReading() {
  const user = useAuthStore((s) => s.auth.user?.id)
  const key = `academy.reading.${user ?? 'guest'}`
  const [prefs, setPrefs] = useState(() => {
    const defaults = {
      done: [] as number[],
      saved: [] as number[],
      list: false,
    }
    try {
      const stored = JSON.parse(localStorage.getItem(key) || 'null')
      if (Array.isArray(stored?.done) && Array.isArray(stored?.saved)) {
        return stored as typeof defaults
      }
    } catch {
      /* Reading also works without persistent browser storage. */
    }
    return defaults
  })
  function save(next: typeof prefs) {
    setPrefs(next)
    try {
      localStorage.setItem(key, JSON.stringify(next))
    } catch {
      /* Keep session state. */
    }
  }
  function toggle(name: 'done' | 'saved', id: number) {
    const values = prefs[name]
    save({
      ...prefs,
      [name]: values.includes(id)
        ? values.filter((x) => x !== id)
        : [...values, id],
    })
  }
  return {
    ...prefs,
    toggle,
    showList: (list: boolean) => save({ ...prefs, list }),
  }
}
