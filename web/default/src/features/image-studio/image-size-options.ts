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
import { parseImageDimensions } from './image-parameters'
import type { ImageParameterOption } from './types'

const usualRatios = ['1:1', '4:3', '3:2', '16:9', '3:4', '2:3', '9:16']

export function imageSizeRatio(size: { width: number; height: number }) {
  let a = size.width
  let b = size.height
  while (b) {
    ;[a, b] = [b, a % b]
  }
  return `${size.width / a}:${size.height / a}`
}

export function imageSizeTier(label: string) {
  return /^\s*(\d+(?:\.\d+)?k)\b/i.exec(label)?.[1]?.toUpperCase()
}

export function groupImageSizeOptions(options: ImageParameterOption[]) {
  const groups = new Map<string, ImageParameterOption[]>()
  const otherOptions: ImageParameterOption[] = []
  for (const option of options) {
    const size = parseImageDimensions(option.value)
    if (!size) {
      otherOptions.push(option)
      continue
    }
    const ratio = imageSizeRatio(size)
    const group = groups.get(ratio)
    if (group) group.push(option)
    else groups.set(ratio, [option])
  }
  const orderedGroups = [...groups].sort(([left], [right]) => {
    const defaultRank = usualRatios.length
    const a = usualRatios.indexOf(left)
    const b = usualRatios.indexOf(right)
    return (a < 0 ? defaultRank : a) - (b < 0 ? defaultRank : b)
  })
  return { groups: new Map(orderedGroups), otherOptions }
}
