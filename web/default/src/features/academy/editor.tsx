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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Link, useBlocker, useNavigate } from '@tanstack/react-router'
import {
  ArrowLeft,
  Eye,
  Image as ImageIcon,
  Paperclip,
  Upload,
} from 'lucide-react'
import { useMemo, useRef, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import {
  academyQuery,
  academyError,
  adminPath,
  useAcademy,
  upload,
  download,
  type Article,
  type Catalog,
} from './api'
import { Failure } from './common'
import { parseGuide } from './markdown'
import { GuideProse } from './prose'
import { Reader } from './reader'
import { CoverPicker } from './settings'

type Props = { catalog: Catalog; taxonomy: () => void; preview?: boolean }
const blank: Article = {
  id: 0,
  revision: 0,
  status: 'draft',
  kind: 'guide',
  category: '',
  series: '',
  position: 1,
  platforms: '',
  verified: '',
  tags: '',
  title: '',
  summary: '',
  cover: 'client',
  source: '',
  vendor: '',
  highlights: '',
  note: '',
  body: '',
  files: [],
  date: 0,
  minutes: 1,
}

export function Editor(props: Props & { id: number }) {
  if (!props.id) return <ArticleEditor {...props} initial={blank} />
  return <ExistingEditor {...props} />
}
function ExistingEditor(props: Props & { id: number }) {
  const query = useAcademy<Article>(true, props.id)
  const { t } = useTranslation()
  if (query.isPending) return <p role='status'>{t('Loading...')}</p>
  if (!query.data) return <Failure error={query.error} retry={query.refetch} />
  if (query.data.status === 'trash') {
    return <Link to='/academy-admin'>{t('Trash')}</Link>
  }
  return <ArticleEditor {...props} initial={query.data} />
}

function Field(props: { label: string; children: ReactNode }) {
  return (
    <label className='form-field'>
      {props.label}
      {props.children}
    </label>
  )
}

function ArticleEditor(props: Props & { initial: Article }) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const client = useQueryClient()
  const [a, set] = useState(props.initial)
  const [mode, setMode] = useState<'write' | 'split' | 'preview'>('split')
  const [preview, setPreview] = useState(false)
  const [dragging, setDragging] = useState(false)
  const [uploading, setUploading] = useState(false)
  const alternateNote = useRef('')
  const dirty = useRef(false)
  const [changed, setChanged] = useState(false)
  const [error, setError] = useState('')
  const input = useRef<HTMLTextAreaElement>(null)
  const picture = useRef<HTMLInputElement>(null)
  const attachment = useRef<HTMLInputElement>(null)
  const body = a.body ?? ''
  const guide = a.kind === 'guide'
  const { blocks } = useMemo(() => parseGuide(body), [body])
  const save = useMutation({
    mutationFn: async (publish: boolean): Promise<Article> => {
      const response = await api.post(
        `${adminPath}/articles`,
        { entry: a, publish },
        { skipErrorHandler: true }
      )
      return requireServerSuccess(response.data).data
    },
    onSuccess: (entry, publish) => {
      dirty.current = false
      setChanged(false)
      set(entry)
      toast.success(publish ? t('Published') : t('Draft saved'))
      void client.invalidateQueries({ queryKey: academyQuery })
      if (publish || !a.id) {
        void navigate({
          to: '/academy-admin',
          search: publish ? {} : { edit: entry.id },
          replace: true,
        })
      }
    },
    onError: (e) => setError(academyError(e)),
  })
  const pending = uploading || save.isPending
  useBlocker({
    shouldBlockFn: () =>
      uploading ||
      (dirty.current && !window.confirm(t('Discard unsaved changes?'))),
    enableBeforeUnload: pending || changed,
  })
  function update(patch: Partial<Article>) {
    dirty.current = true
    setChanged(true)
    setError('')
    set((prev) => ({ ...prev, ...patch }))
  }
  function insert(prefix: string, suffix = '', wrapSelection = true) {
    const end = input.current?.selectionEnd ?? body.length
    const start = wrapSelection ? (input.current?.selectionStart ?? end) : end
    const selected = body.slice(start, end)
    const content = prefix.startsWith('> ')
      ? selected.replaceAll('\n', '\n> ')
      : selected
    const before = body.slice(0, start)
    const after = body.slice(end)
    const lead = before && !before.endsWith('\n\n') ? '\n\n' : ''
    const tail = after && !after.startsWith('\n\n') ? '\n\n' : ''
    const left = before + lead + prefix + content
    update({ body: left + suffix + tail + after })
    if (mode === 'preview') setMode('split')
    requestAnimationFrame(() => {
      input.current?.focus()
      input.current?.setSelectionRange(left.length, left.length)
    })
  }
  async function add(files: File[], inline: boolean) {
    if (pending || !files.length) return
    if (!inline && files.length + a.files.length > 5) {
      setError(t('Up to five attachments per article.'))
      return
    }
    setUploading(true)
    setError('')
    try {
      if (inline) {
        const asset = await upload(files[0], true)
        const caption = asset.name
          .replaceAll(']', '')
          .replaceAll('[', '')
          .replaceAll('\\', '')
        insert(`![${caption}](academy:${asset.id})\n\n`, '', false)
      } else {
        const next = [...a.files]
        for (const file of files) {
          next.push(await upload(file, false))
          update({ files: [...next] })
        }
      }
    } catch (e) {
      setError(academyError(e))
    } finally {
      setUploading(false)
    }
  }
  const snippets: [string, string, string?][] = [
    [t('Step heading'), '## '],
    [t('Tip'), '> [!TIP]\n> '],
    [t('Warning'), '> [!WARNING]\n> '],
    [t('Caution'), '> [!CAUTION]\n> '],
    ['YAML', '```yaml\n', '\n```'],
    ['Bash', '```bash\n', '\n```'],
    [
      t('Table'),
      `| ${t('Name')} | ${t('Value')} |\n| --- | --- |\n| `,
      ' |  |',
    ],
  ]
  const publishable = !!(
    a.title.trim() &&
    a.summary.trim() &&
    body.trim() &&
    a.category &&
    (guide
      ? a.platforms.trim() && a.verified
      : !a.source.trim() || /^https?:\/\//i.test(a.source.trim()))
  )
  if (preview || (props.preview && a.id > 0)) {
    return (
      <>
        <div className='bulk-strip'>
          <strong>{t('Draft preview')}</strong>
          <button
            type='button'
            className='btn'
            onClick={() => {
              if (props.preview) {
                void navigate({
                  to: '/academy-admin',
                  search: { edit: a.id },
                  replace: true,
                })
              }
              setPreview(false)
            }}
          >
            <ArrowLeft />
            {t('Back to editing')}
          </button>
        </div>
        <Reader
          preview
          catalog={props.catalog}
          item={{
            ...a,
            minutes: Math.max(1, Math.ceil(body.length / 400)),
          }}
        />
      </>
    )
  }
  return (
    <>
      <header className='admin-head'>
        <div className='ac-row'>
          <Link to='/academy-admin' search={{}} className='btn sm ghost'>
            <ArrowLeft />
            {t('Articles')}
          </Link>
          <h1>{a.id ? t('Edit article') : t('New article')}</h1>
          {changed && <span className='badge'>{t('Unsaved changes')}</span>}
        </div>
        <div className='ac-row'>
          <button
            type='button'
            disabled={pending || !a.title.trim()}
            className='btn'
            onClick={() => save.mutate(false)}
          >
            {t('Save draft')}
          </button>
          <button
            type='button'
            disabled={pending}
            className='btn'
            onClick={() => setPreview(true)}
          >
            <Eye />
            {t('Preview')}
          </button>
          <button
            type='button'
            disabled={pending || !publishable}
            className='btn primary'
            onClick={() => save.mutate(true)}
          >
            {a.status === 'live' ? t('Publish update') : t('Publish')}
          </button>
        </div>
      </header>
      {error && (
        <p className='ac-error' role='alert'>
          {error}
        </p>
      )}
      {pending && <p role='status'>{t('Loading...')}</p>}
      <fieldset className='editor-layout' disabled={pending}>
        <div className='editor-left-col'>
          <div className='editor-panel'>
            <textarea
              rows={1}
              aria-label={t('Title')}
              className='editor-title-input'
              placeholder={t('Article title')}
              maxLength={180}
              value={a.title}
              onChange={(e) =>
                update({ title: e.target.value.replaceAll('\n', ' ') })
              }
            />
            <textarea
              aria-label={t('Summary')}
              className='editor-summary-input'
              placeholder={t('Summary')}
              rows={2}
              maxLength={600}
              value={a.summary}
              onChange={(e) => update({ summary: e.target.value })}
            />
            <div className='md-toolbar'>
              <div className='md-tools'>
                {snippets.map(([label, prefix, suffix]) => (
                  <button
                    type='button'
                    className='btn sm ghost'
                    key={label}
                    onClick={() => insert(prefix, suffix)}
                  >
                    {label}
                  </button>
                ))}
                <button
                  type='button'
                  className='btn sm ghost'
                  onClick={() => picture.current?.click()}
                >
                  <ImageIcon />
                  {t('Insert screenshot')}
                </button>
                <button
                  type='button'
                  className='btn sm ghost'
                  onClick={() => attachment.current?.click()}
                >
                  <Paperclip />
                  {t('Add attachment')}
                </button>
              </div>
              <div className='seg-tabs'>
                {(
                  [
                    ['write', t('Write')],
                    ['split', t('Split view')],
                    ['preview', t('Preview')],
                  ] as const
                ).map(([key, label]) => (
                  <button
                    type='button'
                    key={key}
                    className={`seg-tab${mode === key ? ' active' : ''}`}
                    aria-pressed={mode === key}
                    onClick={() => setMode(key)}
                  >
                    {label}
                  </button>
                ))}
              </div>
            </div>
            <input
              type='file'
              hidden
              accept='image/png,image/jpeg,image/webp'
              ref={picture}
              onChange={(e) => {
                void add([...(e.target.files ?? [])], true)
                e.target.value = ''
              }}
            />
            <div className={`md-split ${mode}-only`}>
              {mode !== 'preview' && (
                <textarea
                  ref={input}
                  className='md-textarea'
                  aria-label='Markdown'
                  placeholder={t('Write Markdown or paste a screenshot…')}
                  value={body}
                  onChange={(e) => update({ body: e.target.value })}
                  onPaste={(e) => {
                    if (e.clipboardData.files.length) {
                      e.preventDefault()
                      void add([...e.clipboardData.files], true)
                    }
                  }}
                  onDragOver={(e) => e.preventDefault()}
                  onDrop={(e) => {
                    if (e.dataTransfer.files.length) {
                      e.preventDefault()
                      void add([...e.dataTransfer.files], true)
                    }
                  }}
                />
              )}
              {mode !== 'write' && (
                <div className='md-preview-pane'>
                  <GuideProse blocks={blocks} />
                </div>
              )}
            </div>
          </div>
          <section className='attach-card'>
            <header className='attach-head'>
              <strong>
                {t('Attachments')} ({a.files.length}/5)
              </strong>
              <button
                type='button'
                className='btn sm primary'
                onClick={() => attachment.current?.click()}
                disabled={a.files.length >= 5}
              >
                <Upload />
                {t('Upload')}
              </button>
            </header>
            <input
              hidden
              ref={attachment}
              type='file'
              multiple
              accept='.txt,.md,.yaml,.yml,.json,.conf,.ini,.pdf,.png,.jpg,.jpeg,.webp'
              onChange={(e) => {
                void add([...(e.target.files ?? [])], false)
                e.target.value = ''
              }}
            />
            <button
              type='button'
              className={
                dragging ? 'attach-dropzone dragging' : 'attach-dropzone'
              }
              onDragEnter={() => setDragging(true)}
              onDragLeave={() => setDragging(false)}
              onClick={() => attachment.current?.click()}
              onDragOver={(e) => e.preventDefault()}
              onDrop={(e) => {
                e.preventDefault()
                setDragging(false)
                void add([...e.dataTransfer.files], false)
              }}
            >
              {t('Drop files here or click to upload')} · YAML / JSON / TXT / MD
              / CONF / INI / PDF ≤ 20 MB · PNG / JPG / WebP ≤ 5 MB
            </button>
            <div className='attach-list'>
              {a.files.map((f) => (
                <div className='attach-item' key={f.id}>
                  <span className='ac-grow'>
                    {f.name} · {Math.ceil(f.size / 1024)} KB
                  </span>
                  <button
                    type='button'
                    className='btn sm'
                    onClick={() => void download(f)}
                  >
                    {t('Download')}
                  </button>
                  <button
                    type='button'
                    className='btn sm danger'
                    onClick={() =>
                      update({ files: a.files.filter((x) => x.id !== f.id) })
                    }
                  >
                    {t('Remove')}
                  </button>
                </div>
              ))}
            </div>
          </section>
        </div>
        <aside className='editor-meta-card'>
          <strong>{t('Article details')}</strong>
          <Field label={t('Type')}>
            <select
              className='field-select'
              value={a.kind}
              onChange={(e) => {
                update({
                  kind: e.target.value === 'guide' ? 'guide' : 'news',
                  note: alternateNote.current,
                })
                alternateNote.current = a.note
              }}
            >
              <option value='guide'>{t('Guides')}</option>
              <option value='news'>{t('Platform news')}</option>
            </select>
          </Field>
          <Field label={`${t('Category')} *`}>
            <select
              className='field-select'
              value={a.category}
              onChange={(e) => update({ category: e.target.value })}
            >
              <option value=''>{t('Select category')}</option>
              {props.catalog.categories.map((x) => (
                <option key={x.id} value={x.id}>
                  {x.name}
                </option>
              ))}
            </select>
          </Field>
          <button type='button' className='btn sm' onClick={props.taxonomy}>
            {t('Categories and collections')}
          </button>
          {guide ? (
            <>
              <Field label={t('Collections')}>
                <select
                  className='field-select'
                  value={a.series}
                  onChange={(e) => update({ series: e.target.value })}
                >
                  <option value=''>{t('None')}</option>
                  {props.catalog.series.map((x) => (
                    <option key={x.id} value={x.id}>
                      {x.name}
                    </option>
                  ))}
                </select>
              </Field>
              {a.series && (
                <Field label={t('Chapter order')}>
                  <input
                    type='number'
                    min='0'
                    max='100000'
                    className='field-input'
                    value={a.position}
                    onChange={(e) =>
                      update({ position: Number(e.target.value) })
                    }
                  />
                </Field>
              )}
            </>
          ) : (
            <>
              <Field label={`${t('Original source')} (${t('Optional')})`}>
                <input
                  type='url'
                  className='field-input'
                  value={a.source}
                  placeholder='https://'
                  onChange={(e) => update({ source: e.target.value.trim() })}
                />
              </Field>
              <Field label={t('Provider')}>
                <input
                  className='field-input'
                  value={a.vendor}
                  onChange={(e) => update({ vendor: e.target.value })}
                />
              </Field>
            </>
          )}
          <Field label={guide ? `${t('Platform')} *` : t('Platform')}>
            <input
              className='field-input'
              value={a.platforms}
              placeholder='Windows · macOS / iOS'
              onChange={(e) => update({ platforms: e.target.value })}
            />
          </Field>
          <Field label={guide ? `${t('Last verified')} *` : t('Last verified')}>
            <input
              className='field-input'
              type='date'
              value={a.verified}
              onChange={(e) => update({ verified: e.target.value })}
            />
          </Field>
          <Field label={guide ? t('Prerequisites') : t('Key takeaway')}>
            <textarea
              className='field-textarea'
              rows={2}
              value={a.note}
              onChange={(e) => update({ note: e.target.value })}
            />
          </Field>
          {!guide && (
            <>
              <Field label={t('Who is affected')}>
                <textarea
                  className='field-textarea'
                  rows={2}
                  maxLength={300}
                  value={a.impact ?? ''}
                  onChange={(e) => update({ impact: e.target.value })}
                />
              </Field>
              <Field label={t('Recommended action')}>
                <textarea
                  className='field-textarea'
                  rows={2}
                  maxLength={300}
                  value={a.actionAdvice ?? ''}
                  onChange={(e) => update({ actionAdvice: e.target.value })}
                />
              </Field>
            </>
          )}
          <Field label={t('Highlights (one per line)')}>
            <textarea
              className='field-textarea'
              rows={3}
              value={a.highlights}
              onChange={(e) => update({ highlights: e.target.value })}
            />
          </Field>
          <strong>{t('Cover')}</strong>
          <CoverPicker value={a.cover} change={(cover) => update({ cover })} />
          <Field label={t('Tags')}>
            <input
              className='field-input'
              value={a.tags}
              onChange={(e) => update({ tags: e.target.value })}
            />
          </Field>
          {!publishable && (
            <small>
              {t(
                'Fill in the title, summary, body and required fields to publish.'
              )}
            </small>
          )}
        </aside>
      </fieldset>
    </>
  )
}
