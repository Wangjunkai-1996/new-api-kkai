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
import type { ApiKeyGroupOption } from '../components/api-key-group-combobox'

export function groupRoutes(
  groups: string[],
  options: ApiKeyGroupOption[],
  modelLimits: string[],
  modelMatchNames?: Record<string, string[]>
) {
  const allowed = new Set(modelLimits)
  const byGroup = new Map(options.map((option) => [option.value, option]))
  const byModel = new Map<string, ApiKeyGroupOption[]>()
  for (const group of groups) {
    const option = byGroup.get(group)
    if (!option) continue
    for (const model of new Set(option.models)) {
      if (allowed.size && !allowed.has(model)) {
        const aliases =
          modelMatchNames && Object.hasOwn(modelMatchNames, model)
            ? modelMatchNames[model]
            : undefined
        if (
          !Array.isArray(aliases) ||
          !aliases.some((name) => allowed.has(name))
        ) {
          continue
        }
      }
      const members = byModel.get(model) ?? []
      members.push(option)
      byModel.set(model, members)
    }
  }
  return [...byModel]
}
