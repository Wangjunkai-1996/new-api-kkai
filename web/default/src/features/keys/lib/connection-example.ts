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
import type { CCSwitchApp } from './cc-switch-defaults'
import { getCCSwitchEndpoint } from './cc-switch-url'

type CodeTab = 'CLI' | 'cURL'

function quote(value: string) {
  return `'${value.replaceAll("'", "'\\''")}'`
}

export function buildCurlCommand(
  endpoint: string,
  model: string,
  secret: string,
  source: 'overview' | 'cc-switch'
) {
  const overview = source === 'overview'
  const content = overview ? 'Say hello in one sentence.' : 'Hello'
  const body = JSON.stringify({
    model,
    messages: [{ role: 'user', content }],
    max_tokens: overview ? 128 : undefined,
  })
  const auth = `  -H ${quote(`Authorization: Bearer ${secret}`)}`
  const json = "  -H 'Content-Type: application/json'"
  const headers = overview ? [json, auth] : [auth, json]
  return [`curl ${quote(endpoint)}`, ...headers, `  -d ${quote(body)}`].join(
    ' \\\n'
  )
}

export function connectionExample(
  tab: CodeTab,
  app: CCSwitchApp,
  model: string,
  key: string
) {
  const endpoint = getCCSwitchEndpoint(app)
  const secret = key.startsWith('sk-') ? key : `sk-${key}`
  if (tab === 'cURL') {
    const url = `${getCCSwitchEndpoint('codex')}/chat/completions`
    return buildCurlCommand(url, model, secret, 'cc-switch')
  }
  switch (app) {
    case 'claude':
      return [
        `export ANTHROPIC_BASE_URL=${quote(endpoint)}`,
        `export ANTHROPIC_AUTH_TOKEN=${quote(secret)}`,
        `export ANTHROPIC_MODEL=${quote(model)}`,
        'claude',
      ].join('\n')
    case 'codex':
      return [
        `export OPENAI_BASE_URL=${quote(endpoint)}`,
        `export OPENAI_API_KEY=${quote(secret)}`,
        `codex -m ${quote(model)}`,
      ].join('\n')
    case 'gemini':
      return [
        `export GOOGLE_GEMINI_BASE_URL=${quote(endpoint)}`,
        `export GEMINI_API_KEY=${quote(secret)}`,
        `gemini -m ${quote(model)}`,
      ].join('\n')
  }
}
