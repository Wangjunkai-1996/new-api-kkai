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
import { publicApiAddress } from '@/lib/host-scope'

// This runs inside CC Switch. Keep it ASCII and small: Windows protocol
// handlers can silently drop long URLs even after the user accepts the prompt.
// GetTokenUsage checks expiry and key quota. Only user_* fields describe the wallet.
const CC_SWITCH_TOKEN_USAGE_SCRIPT = `({
  request:{url:"{{baseUrl}}/api/usage/token/",method:"GET",headers:{Authorization:"Bearer {{apiKey}}","User-Agent":"cc-switch/1.0"}},
  extractor:function(r){
    const d=r?.data,fail=invalidMessage=>({isValid:false,invalidMessage});
    if(!d||r.code===false||r.success===false)return fail(r?.message||r?.error?.message||"Query failed");
    if(!d.token_is_valid)return fail(d.token_invalid_reason||"Token unavailable");
    if(d.user_total_available==null)return fail("Balance query unavailable");
    if(d.user_total_available<=0)return fail("User balance exhausted");
    const u=d.quota_display_type||"USD",custom=u==="CUSTOM";
    const rate=custom?d.custom_currency_exchange_rate:u==="CNY"?d.usd_exchange_rate:1;
    const convert=v=>u==="TOKENS"?v:v/(d.quota_per_unit||500000)*(rate||1);
    return {isValid:true,planName:"User Balance",remaining:convert(d.user_total_available),
      used:convert(d.user_total_used),total:convert(d.user_total_granted),
      unit:custom?d.custom_currency_symbol||u:u};
  }
})`.replaceAll(/\n\s*/g, '')

export function getCCSwitchServerAddress(): string {
  if (typeof window === 'undefined') return ''
  const url = new URL(window.location.href)
  // The browser's current host is the tenant API host; cached status can point elsewhere.
  if (
    url.protocol === 'http:' &&
    !['localhost', '127.0.0.1', '[::1]'].includes(url.hostname)
  ) {
    url.protocol = 'https:'
  }
  return publicApiAddress(url.origin)
}

function appendPath(base: string, path: string): string {
  return `${base.replace(/\/+$/, '')}/${path.replace(/^\/+/, '')}`
}

export function getCCSwitchEndpoint(app: string): string {
  const serverAddress = getCCSwitchServerAddress()
  return app === 'codex' ? appendPath(serverAddress, 'v1') : serverAddress
}

// The token models endpoint lists names only. Limit the provider-wide opt-in
// to verified platform routes until the endpoint exposes transport support.
const CODEX_WS_GROUPS = new Set([
  'default',
  'KK 座上宾',
  'GPT - 企业专用',
  'svip',
  'GPT - 官 KEY',
  'GPT - 企业 Fast',
])
const CODEX_WS_MODELS = new Set([
  'gpt-6.3-astra',
  'gpt-6.2-astra',
  'gpt-6.2-sol',
  'gpt-6.1-sol',
  'gpt-6-astra',
  'gpt-6-sol',
  'gpt-6-luna',
  'gpt-5.6-sol',
  'gpt-5.6-luna',
])

function supportsCodexWebSockets(group: string, model: string) {
  if (!CODEX_WS_GROUPS.has(group)) return false
  if (model === 'gpt-6.1-terra') {
    return ['GPT - 企业专用', 'svip', 'GPT - 官 KEY'].includes(group)
  }
  if (model === 'gpt-5.6-terra') return group !== 'GPT - 企业 Fast'
  return CODEX_WS_MODELS.has(model)
}

// The URL builder is shared by the existing API key action and the usage guide.
export function buildCCSwitchURL(
  app: string,
  name: string,
  models: Record<string, string>,
  apiKey: string,
  platformGroup = ''
): string {
  const serverAddress = getCCSwitchServerAddress()
  const endpoint = getCCSwitchEndpoint(app)
  const params = new URLSearchParams()
  params.set('resource', 'provider')
  params.set('app', app)
  params.set('name', name)
  params.set('endpoint', endpoint)
  params.set('apiKey', apiKey)
  if (app === 'codex' && supportsCodexWebSockets(platformGroup, models.model)) {
    // Keep one reconnect for both native WS and the client's SSE fallback.
    params.set('configFormat', 'toml')
    params.set(
      'config',
      btoa(`model_reasoning_effort = "high"

[model_providers.custom]
supports_websockets = true
stream_max_retries = 1`)
    )
  }
  for (const [key, value] of Object.entries(models)) {
    if (value) params.set(key, value)
  }
  params.set('homepage', serverAddress)
  params.set('enabled', 'true')
  params.set('usageEnabled', 'true')
  params.set('usageScript', btoa(CC_SWITCH_TOKEN_USAGE_SCRIPT))
  params.set('usageBaseUrl', serverAddress)
  params.set('usageAutoInterval', '30')
  return `ccswitch://v1/import?${params.toString()}`
}

const PREFERRED_LENGTH = 1800
const MAX_LENGTH = 2000

export type CCSwitchLaunchResult =
  | 'requested'
  | 'compatibility'
  | 'too-long'
  | 'blocked'

// Length is measured after percent encoding. Never truncate the key, models
// or provider config, and never expose the URL through errors or UI state.
export function launchCCSwitch(
  url: string,
  compatibility = false
): CCSwitchLaunchResult {
  const link = new URL(url)
  if (link.protocol !== 'ccswitch:') return 'blocked'
  const compact = compatibility || link.href.length > MAX_LENGTH
  if (compact) {
    for (const key of [
      'usageEnabled',
      'usageScript',
      'usageBaseUrl',
      'usageAutoInterval',
    ]) {
      link.searchParams.delete(key)
    }
  }
  if (link.href.length > PREFERRED_LENGTH) link.searchParams.delete('homepage')
  if (link.href.length > MAX_LENGTH) return 'too-long'

  try {
    window.location.href = link.href
    return compact ? 'compatibility' : 'requested'
  } catch {
    return 'blocked'
  }
}
