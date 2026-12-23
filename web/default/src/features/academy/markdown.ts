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
import { Marked, type Token } from 'marked'

export const parser = new Marked({
  gfm: true,
  renderer: { html: () => '', image: () => '' },
})

export type GuideBlock = { block: Token; id: string }

export function parseGuide(text: string) {
  const headings: { id: string; title: string }[] = []
  let offset = 0
  const blocks: GuideBlock[] = parser.lexer(text).map((block) => {
    const id = `section-${offset}`
    offset += block.raw.length
    if (block.type === 'heading' && block.depth <= 3) {
      headings.push({ id, title: block.text })
    }
    return { id, block }
  })
  return { blocks, headings }
}
