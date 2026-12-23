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
import DOMPurify from 'dompurify'
import { CircleCheck, Copy, TriangleAlert, ShieldAlert } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { useCopyToClipboard } from '@/hooks/use-copy-to-clipboard'
import { api } from '@/lib/api'

import { adminPath, publicPath } from './api'
import { Modal } from './common'
import { parser, type GuideBlock } from './markdown'

function SafeMarkdown(props: { source: string }) {
  const html = useMemo(
    () =>
      DOMPurify.sanitize(parser.parse(props.source, { async: false }), {
        ALLOWED_TAGS: [
          'p',
          'strong',
          'em',
          'del',
          'blockquote',
          'a',
          'ul',
          'ol',
          'li',
          'code',
          'pre',
          'table',
          'thead',
          'tbody',
          'tr',
          'th',
          'td',
          'br',
          'hr',
          'h4',
          'h5',
          'h6',
        ],
        ALLOWED_ATTR: ['href', 'title'],
        ALLOW_DATA_ATTR: false,
        ALLOW_ARIA_ATTR: false,
        ALLOWED_URI_REGEXP: /^(?:https?:\/\/|\/(?![/\\])|#)/i,
      }),
    [props.source]
  )
  return <div dangerouslySetInnerHTML={{ __html: html }} />
}

function Screenshot(props: {
  asset: string
  caption: string
  articleId?: number
}) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const [image, setImage] = useState('')
  const [failed, setFailed] = useState(false)
  useEffect(() => {
    if (props.articleId !== undefined) return
    const controller = new AbortController()
    let url = ''
    void api
      .get<Blob>(`${adminPath}/files/${props.asset}`, {
        responseType: 'blob',
        signal: controller.signal,
        disableDuplicate: true,
        skipErrorHandler: true,
      })
      .then((res) => {
        if (controller.signal.aborted) return
        if (res.data.type !== 'image/jpeg') {
          setFailed(true)
          return
        }
        url = URL.createObjectURL(res.data)
        setImage(url)
      })
      .catch(() => {
        if (!controller.signal.aborted) setFailed(true)
      })
    return () => {
      controller.abort()
      if (url) URL.revokeObjectURL(url)
    }
  }, [props.articleId, props.asset])
  const src =
    props.articleId === undefined
      ? image
      : `${publicPath}/articles/${props.articleId}/images/${props.asset}`
  if (failed) return <p role='alert'>{t('Image unavailable')}</p>
  return (
    <figure>
      {src && (
        <button
          type='button'
          aria-label={t('Enlarge image')}
          onClick={() => setOpen(true)}
        >
          <img
            loading='lazy'
            alt={props.caption}
            src={src}
            onError={() => setFailed(true)}
          />
        </button>
      )}
      <figcaption>{props.caption}</figcaption>
      {open && (
        <Modal
          title={props.caption || t('Image')}
          wide
          close={() => setOpen(false)}
        >
          <img src={src} alt={props.caption} />
        </Modal>
      )}
    </figure>
  )
}

export function GuideProse(props: {
  blocks: GuideBlock[]
  articleId?: number
}) {
  const { t } = useTranslation()
  const { copyToClipboard, copiedText } = useCopyToClipboard()
  return (
    <div className='academy-prose'>
      {props.blocks.map(({ block, id }) => {
        if (block.type === 'space' || block.type === 'html') return null
        if (block.type === 'heading' && block.depth <= 3) {
          const Heading = block.depth === 3 ? 'h3' : 'h2'
          return (
            <Heading key={id} id={id}>
              {block.text}
            </Heading>
          )
        }
        if (block.type === 'code') {
          return (
            <div key={id} className='code-block'>
              <div className='code-head'>
                <span>{block.lang || 'TEXT'}</span>
                <button
                  type='button'
                  className='btn sm'
                  onClick={() => void copyToClipboard(block.text)}
                >
                  <Copy />
                  {copiedText === block.text ? t('Copied') : t('Copy')}
                </button>
              </div>
              <pre>
                <code>{block.text}</code>
              </pre>
            </div>
          )
        }
        if (block.type === 'blockquote') {
          const tag = block.text.match(/^\[!(TIP|WARNING|CAUTION)\]\s*/i)
          if (tag) {
            const kind = tag[1].toUpperCase()
            let name = 'tip',
              label = t('Tip'),
              Icon = CircleCheck
            if (kind === 'WARNING') {
              name = 'warn'
              label = t('Warning')
              Icon = TriangleAlert
            }
            if (kind === 'CAUTION') {
              name = 'danger'
              label = t('Caution')
              Icon = ShieldAlert
            }
            return (
              <aside key={id} className={`callout ${name}`}>
                <div className='callout-title'>
                  <Icon />
                  {label}
                </div>
                <SafeMarkdown source={block.text.slice(tag[0].length)} />
              </aside>
            )
          }
        }
        const shot = block.raw
          .trim()
          .match(/^!\[([^\]\n]*)\]\(academy:([a-f0-9-]{36})\)$/)
        if (shot) {
          return (
            <Screenshot
              key={shot[2] + id}
              articleId={props.articleId}
              asset={shot[2]}
              caption={shot[1]}
            />
          )
        }
        if (block.type === 'table') {
          return (
            <div className='table-wrap' key={id}>
              <SafeMarkdown source={block.raw} />
            </div>
          )
        }
        return <SafeMarkdown key={id} source={block.raw} />
      })}
    </div>
  )
}
