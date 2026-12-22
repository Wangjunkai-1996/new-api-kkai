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
import {
  createContext,
  useContext,
  type Dispatch,
  type SetStateAction,
} from 'react'

export type AuthMascotMood =
  | 'idle'
  | 'typing'
  | 'password'
  | 'peek'
  | 'error'
  | 'success'
  | 'wave'

export interface AuthMascotContextValue {
  mood: AuthMascotMood
  trackingProgress: number
  shakeKey: number
  setMood: Dispatch<SetStateAction<AuthMascotMood>>
  setTrackingProgress: (progress: number) => void
  triggerErrorShake: () => void
}

const noop = () => {}

const defaultMascotContext: AuthMascotContextValue = {
  mood: 'idle',
  trackingProgress: 0.5,
  shakeKey: 0,
  setMood: noop,
  setTrackingProgress: noop,
  triggerErrorShake: noop,
}

export const AuthMascotContext =
  createContext<AuthMascotContextValue>(defaultMascotContext)

export function useAuthMascot(): AuthMascotContextValue {
  return useContext(AuthMascotContext)
}
