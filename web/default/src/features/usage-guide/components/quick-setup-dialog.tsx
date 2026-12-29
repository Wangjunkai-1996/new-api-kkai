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
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { ArrowUpRight } from 'lucide-react'
import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Combobox } from '@/components/ui/combobox'
import { Label } from '@/components/ui/label'
import { useSiteConfig } from '@/features/site-config'
import { useConsoleContract } from '@/hooks/use-console-contract'
import { useMediaQuery } from '@/hooks/use-media-query'
import { getUserGroups } from '@/lib/api'
import { copyToClipboard } from '@/lib/copy-to-clipboard'
import { getUserGroupDisplayName } from '@/lib/group-display'
import { handleServerError } from '@/lib/handle-server-error'
import { getCurrentHost } from '@/lib/host-scope'
import { useAuthStore } from '@/stores/auth-store'

import {
  createApiKey,
  fetchTokenKey,
  getApiKey,
  getTokenModels,
} from '../../keys/api'
import { CCSwitchLaunchFeedback } from '../../keys/components/dialogs/cc-switch-launch-feedback'
import {
  CC_SWITCH_RECOMMENDED_MODELS,
  type CCSwitchApp,
} from '../../keys/lib/cc-switch-defaults'
import {
  buildCCSwitchURL,
  getCCSwitchEndpoint,
  launchCCSwitch,
  type CCSwitchLaunchResult,
} from '../../keys/lib/cc-switch-url'
import { USAGE_TOOLS } from '../catalog'

export type QuickSetupPreset = 'gpt' | 'claude-code'

export interface QuickSetupDialogProps {
  preset: QuickSetupPreset | null
  onClose: () => void
}

type FlowStage =
  | 'prepare'
  | 'manual-before-create'
  | 'creating'
  | 'loading-models'
  | 'select-model'
  | 'created-no-model'
  | 'created-model-error'
  | 'created-key-error'
  | 'created-unknown'
  | 'ready-to-launch'
  | 'reading-key'
  | 'confirm-launch'
  | 'launch-result'

type Flow = {
  stage: FlowStage
  launch?: CCSwitchLaunchResult
  keyAction?: 'copy' | 'open' | 'compatibility'
  tokenId?: number
  groupKey?: string
  models: string[]
  selectedModel: string
  modelOverrides: Record<string, string>
  readyConfirmed: boolean
  manual: boolean
  message?: string
}

function QuickSetupAction(args: {
  flow: Flow
  canCreate: boolean
  canOpen: boolean
  isCreating: boolean
  onCreate: (manual: boolean) => void
  onOpen: (autoOpen: boolean) => void
  onClose: () => void
}) {
  const { t } = useTranslation()
  const { flow, canCreate, canOpen, isCreating, onCreate, onOpen, onClose } =
    args
  if (flow.stage === 'launch-result') {
    if (flow.launch === 'too-long') return null
    return (
      <Button disabled={!canOpen} onClick={() => void onOpen(true)}>
        {t('Open CC Switch again')}
      </Button>
    )
  }
  if (isCreating && flow.tokenId) {
    return <Button disabled>{t('Loading...')}</Button>
  }
  if (flow.manual && flow.tokenId) {
    return (
      <Button variant='outline' render={<Link to='/keys' onClick={onClose} />}>
        {t('Open API Keys')}
      </Button>
    )
  }
  if (
    flow.stage === 'ready-to-launch' ||
    flow.stage === 'select-model' ||
    flow.stage === 'confirm-launch'
  ) {
    return (
      <Button
        disabled={!canOpen || isCreating}
        onClick={() => void onOpen(true)}
      >
        {t('Open CC Switch')}
      </Button>
    )
  }
  if (flow.stage === 'manual-before-create') {
    return (
      <Button
        disabled={isCreating || !canCreate}
        onClick={() => void onCreate(true)}
      >
        {t('Create API key')}
      </Button>
    )
  }
  if (flow.tokenId || flow.stage === 'created-unknown') {
    return (
      <Button variant='outline' render={<Link to='/keys' onClick={onClose} />}>
        {t('Open API Keys')}
      </Button>
    )
  }
  return (
    <Button
      disabled={isCreating || !canCreate || !flow.readyConfirmed}
      onClick={() => void onCreate(false)}
    >
      {t('Create key and open CC Switch')}
    </Button>
  )
}

const PRESETS: Record<
  QuickSetupPreset,
  { groupLabel: string; app: CCSwitchApp; tool: string }
> = {
  gpt: { groupLabel: 'GPT-稳定', app: 'codex', tool: 'Codex' },
  'claude-code': {
    groupLabel: 'claudecode-满血企业',
    app: 'claude',
    tool: 'Claude Code',
  },
}

const CLAUDE_MODEL_FIELDS = [
  { key: 'haikuModel', label: 'Haiku Model', required: false },
  { key: 'sonnetModel', label: 'Sonnet Model', required: false },
  { key: 'opusModel', label: 'Opus Model', required: false },
] as const

function initialFlow(): Flow {
  return {
    stage: 'prepare',
    models: [],
    selectedModel: '',
    modelOverrides: {},
    readyConfirmed: false,
    manual: false,
  }
}

function normalizeKey(value: string): string {
  return value.startsWith('sk-') ? value : `sk-${value}`
}

function chooseModel(
  current: string,
  models: string[],
  recommended: string
): string {
  if (models.includes(current)) return current
  if (models.includes(recommended)) return recommended
  return ''
}

function isActiveToken(
  token: {
    id: number
    group?: string | null
    status: number
    expired_time: number
  },
  tokenId: number,
  group: string
): boolean {
  return (
    token.id === tokenId &&
    token.group === group &&
    token.status === 1 &&
    (token.expired_time === -1 || token.expired_time > Date.now() / 1000)
  )
}

export function QuickSetupDialog(props: QuickSetupDialogProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const userId = useAuthStore((state) => state.auth.user?.id ?? 0)
  const contract = useConsoleContract()
  const siteConfig = useSiteConfig()
  const tenantId = siteConfig.data?.tenant_id ?? 0
  const host = getCurrentHost()
  const flowsRef = useRef<Record<QuickSetupPreset, Flow>>({
    gpt: initialFlow(),
    'claude-code': initialFlow(),
  })
  const [flows, setFlows] = useState<Record<QuickSetupPreset, Flow>>(() => ({
    gpt: initialFlow(),
    'claude-code': initialFlow(),
  }))
  const requestRef = useRef(0)
  // When a slow lookup outlives browser activation, keep the key only until
  // the next direct click. Never put it in the resumable flow or query cache.
  const pendingLaunch = useRef<{
    secret: string
    requestId: number
    expiresAt: number
    timer: ReturnType<typeof setTimeout>
  } | null>(null)
  const clearPendingLaunch = useCallback(() => {
    clearTimeout(pendingLaunch.current?.timer)
    pendingLaunch.current = null
  }, [])
  const cancelledRef = useRef(false)
  const isMobile = useMediaQuery('(max-width: 640px)')
  const identityRef = useRef(`${userId}:${tenantId}:${host}`)
  const activePreset = props.preset
  const flow = activePreset ? flows[activePreset] : initialFlow()
  const config = activePreset ? PRESETS[activePreset] : PRESETS.gpt
  const installTools = USAGE_TOOLS.filter(
    (tool) =>
      tool.id === 'cc-switch' ||
      tool.id === (activePreset === 'gpt' ? 'codex-cli' : 'claude-code')
  )
  const groupsQuery = useQuery({
    queryKey: ['usage-guide-groups', userId, tenantId, host],
    queryFn: getUserGroups,
    enabled: Boolean(activePreset && userId > 0),
    staleTime: 60_000,
    retry: false,
  })
  const matchingGroups = Object.entries(groupsQuery.data?.data ?? {}).filter(
    ([key, info]) =>
      !info.is_auto &&
      !info.is_auto_group &&
      getUserGroupDisplayName(key, info) === config.groupLabel
  )
  const groupKey =
    groupsQuery.data?.success && matchingGroups.length === 1
      ? matchingGroups[0][0]
      : undefined
  const canCreate = Boolean(
    contract.contract?.capabilities.includes('token_create_result_id') &&
    groupKey
  )

  useEffect(() => {
    const identity = `${userId}:${tenantId}:${host}`
    if (identityRef.current === identity) return
    clearPendingLaunch()
    identityRef.current = identity
    requestRef.current += 1
    cancelledRef.current = true
    const reset = { gpt: initialFlow(), 'claude-code': initialFlow() }
    flowsRef.current = reset
    setFlows(reset)
  }, [clearPendingLaunch, host, tenantId, userId])

  const updateFlow = useCallback(
    (preset: QuickSetupPreset, update: (current: Flow) => Flow) => {
      flowsRef.current[preset] = update(flowsRef.current[preset])
      setFlows({ ...flowsRef.current })
    },
    []
  )

  const close = useCallback(() => {
    clearPendingLaunch()
    cancelledRef.current = true
    requestRef.current += 1
    if (props.preset) {
      updateFlow(props.preset, (current) => {
        if (current.stage === 'creating') {
          return {
            ...current,
            stage: 'created-unknown',
            message: t(
              'The result is unknown. Check API Keys before retrying.'
            ),
          }
        }
        if (
          current.stage === 'reading-key' ||
          current.stage === 'confirm-launch'
        ) {
          return { ...current, stage: 'ready-to-launch' }
        }
        if (current.stage === 'loading-models') {
          return { ...current, stage: 'created-model-error' }
        }
        return current
      })
    }
    props.onClose()
  }, [clearPendingLaunch, props, t, updateFlow])

  useEffect(() => {
    if (activePreset) {
      cancelledRef.current = false
      // A preset can also change without the dialog's close handler running.
      const stage = flowsRef.current[activePreset].stage
      if (
        stage === 'reading-key' ||
        stage === 'confirm-launch' ||
        stage === 'loading-models'
      ) {
        updateFlow(activePreset, (state) => ({
          ...state,
          stage:
            stage === 'loading-models'
              ? 'created-model-error'
              : 'ready-to-launch',
        }))
      }
    }
    return () => {
      cancelledRef.current = true
      requestRef.current += 1
      clearPendingLaunch()
    }
  }, [activePreset, clearPendingLaunch, updateFlow])

  const isCurrent = (preset: QuickSetupPreset, requestId: number) =>
    !cancelledRef.current &&
    requestRef.current === requestId &&
    props.preset === preset &&
    useAuthStore.getState().auth.user?.id === userId

  const isSameIdentity = () =>
    identityRef.current === `${userId}:${tenantId}:${host}` &&
    useAuthStore.getState().auth.user?.id === userId

  const loadModels = async (
    preset: QuickSetupPreset,
    tokenId: number,
    requestId: number
  ): Promise<string[] | null> => {
    updateFlow(preset, (current) => ({
      ...current,
      stage: 'loading-models',
      message: undefined,
    }))
    let result
    try {
      result = await getTokenModels(tokenId)
    } catch (error) {
      if (isCurrent(preset, requestId)) {
        updateFlow(preset, (current) => ({
          ...current,
          stage: 'created-model-error',
          message: t('Model loading failed. Please try again.'),
        }))
        handleServerError(error, t('Model loading failed. Please try again.'))
      }
      return null
    }
    if (!isCurrent(preset, requestId)) return null
    if (!result.success) {
      updateFlow(preset, (current) => ({
        ...current,
        stage: 'created-model-error',
        message: result.message,
      }))
      return null
    }
    const models = result.data ?? []
    const recommended = CC_SWITCH_RECOMMENDED_MODELS[PRESETS[preset].app]
    updateFlow(preset, (current) => ({
      ...current,
      models,
      selectedModel: chooseModel(current.selectedModel, models, recommended),
      modelOverrides: Object.fromEntries(
        Object.entries(current.modelOverrides).filter(([, value]) =>
          models.includes(value)
        )
      ),
      stage: models.length === 0 ? 'created-no-model' : 'ready-to-launch',
    }))
    return models
  }

  const readSecret = async (
    preset: QuickSetupPreset,
    requestId: number
  ): Promise<string | null> => {
    const current = flowsRef.current[preset]
    if (
      !current.tokenId ||
      !current.groupKey ||
      !isCurrent(preset, requestId)
    ) {
      return null
    }
    let tokenResult
    try {
      tokenResult = await getApiKey(current.tokenId)
    } catch (error) {
      if (isCurrent(preset, requestId)) {
        updateFlow(preset, (flowState) => ({
          ...flowState,
          stage: 'created-key-error',
          message: t('The API key could not be checked. Please try again.'),
        }))
        handleServerError(
          error,
          t('The API key could not be checked. Please try again.')
        )
      }
      return null
    }
    if (!isCurrent(preset, requestId)) return null
    if (
      !tokenResult.success ||
      !tokenResult.data ||
      !isActiveToken(tokenResult.data, current.tokenId, current.groupKey)
    ) {
      updateFlow(preset, (flowState) => ({
        ...flowState,
        stage: 'created-key-error',
        message: t(
          'The API key is no longer available. Open API Keys to manage it.'
        ),
      }))
      return null
    }
    let secretResult
    try {
      secretResult = await fetchTokenKey(current.tokenId)
    } catch (error) {
      if (isCurrent(preset, requestId)) {
        updateFlow(preset, (flowState) => ({
          ...flowState,
          stage: 'created-key-error',
          message: t('The API key could not be read. Please try again.'),
        }))
        handleServerError(
          error,
          t('The API key could not be read. Please try again.')
        )
      }
      return null
    }
    if (!isCurrent(preset, requestId)) return null
    if (!secretResult.success || !secretResult.data?.key) {
      updateFlow(preset, (flowState) => ({
        ...flowState,
        stage: 'created-key-error',
        message: secretResult.message,
      }))
      return null
    }
    const secret = normalizeKey(secretResult.data.key)
    return secret
  }

  const launch = (
    preset: QuickSetupPreset,
    secret: string,
    compatibility: boolean
  ) => {
    const current = flowsRef.current[preset]
    const url = buildCCSwitchURL(
      PRESETS[preset].app,
      PRESETS[preset].groupLabel,
      { ...current.modelOverrides, model: current.selectedModel },
      secret,
      siteConfig.data?.tenant_id === 0 ? current.groupKey : undefined
    )
    const result = launchCCSwitch(url, compatibility)
    updateFlow(preset, (state) => ({
      ...state,
      stage: 'launch-result',
      launch: result,
    }))
  }

  const fetchSecretAndOpen = async (
    preset: QuickSetupPreset,
    requestId: number,
    compatibility = false
  ) => {
    if (!flowsRef.current[preset].selectedModel) return
    updateFlow(preset, (state) => ({
      ...state,
      stage: 'reading-key',
      keyAction: compatibility ? 'compatibility' : 'open',
    }))
    const secret = await readSecret(preset, requestId)
    if (!secret || !isCurrent(preset, requestId)) return
    if (navigator.userActivation?.isActive === false) {
      const timeout = 30_000
      pendingLaunch.current = {
        secret,
        requestId,
        expiresAt: Date.now() + timeout,
        timer: setTimeout(() => {
          clearPendingLaunch()
          if (isCurrent(preset, requestId)) {
            updateFlow(preset, (state) => ({
              ...state,
              stage: 'ready-to-launch',
            }))
          }
        }, timeout),
      }
      updateFlow(preset, (state) => ({ ...state, stage: 'confirm-launch' }))
      return
    }
    launch(preset, secret, compatibility)
  }

  const create = async (manual: boolean) => {
    if (
      !activePreset ||
      !canCreate ||
      !groupKey ||
      (!manual && !flow.readyConfirmed)
    ) {
      return
    }
    const preset = activePreset
    const selectedGroupKey = groupKey
    const requestId = ++requestRef.current
    cancelledRef.current = false
    updateFlow(preset, (current) => ({
      ...current,
      stage: 'creating',
      groupKey: selectedGroupKey,
      message: undefined,
    }))
    try {
      const result = await createApiKey({
        name: PRESETS[preset].groupLabel,
        group: selectedGroupKey,
        expired_time: -1,
        remain_quota: 0,
        unlimited_quota: true,
        model_limits_enabled: false,
        model_limits: '',
        allow_ips: '',
        cross_group_retry: false,
      })
      if (!isSameIdentity()) return
      if (!result.success) {
        updateFlow(preset, (current) => ({
          ...current,
          stage: 'prepare',
          message: result.message,
        }))
        return
      }
      const tokenId = result.data?.id
      if (
        typeof tokenId !== 'number' ||
        !Number.isInteger(tokenId) ||
        tokenId <= 0
      ) {
        updateFlow(preset, (current) => ({
          ...current,
          stage: 'created-unknown',
          message: t(
            'The key may have been created. Check API Keys before retrying.'
          ),
        }))
        return
      }
      updateFlow(preset, (current) => ({
        ...current,
        tokenId,
        manual,
        stage: 'created-model-error',
        message: undefined,
      }))
      void queryClient.invalidateQueries({ queryKey: ['keys'] })
      if (!isCurrent(preset, requestId)) return
      const models = await loadModels(preset, tokenId, requestId)
      if (!models || !isCurrent(preset, requestId)) return
      const recommended = CC_SWITCH_RECOMMENDED_MODELS[PRESETS[preset].app]
      if (!manual && !isMobile && models.includes(recommended)) {
        await fetchSecretAndOpen(preset, requestId)
      }
    } catch (error) {
      if (!isSameIdentity()) return
      const stillOpen = isCurrent(preset, requestId)
      updateFlow(preset, (current) => ({
        ...current,
        stage: 'created-unknown',
        message: t('The result is unknown. Check API Keys before retrying.'),
      }))
      if (stillOpen) {
        handleServerError(
          error,
          t('The result is unknown. Check API Keys before retrying.')
        )
      }
    }
  }

  const openExisting = async (
    autoOpen: boolean,
    compatibility = flow.stage !== 'launch-result' &&
      flow.keyAction === 'compatibility'
  ) => {
    if (!activePreset || !flow.tokenId || !isSameIdentity()) return
    const pending = pendingLaunch.current
    clearPendingLaunch()
    if (
      autoOpen &&
      flow.stage === 'confirm-launch' &&
      pending &&
      Date.now() < pending.expiresAt &&
      isCurrent(activePreset, pending.requestId)
    ) {
      launch(activePreset, pending.secret, compatibility)
      return
    }
    const requestId = ++requestRef.current
    cancelledRef.current = false
    let models: string[] | null
    try {
      models = await loadModels(activePreset, flow.tokenId, requestId)
    } catch (error) {
      if (isCurrent(activePreset, requestId)) {
        updateFlow(activePreset, (state) => ({
          ...state,
          stage: 'created-model-error',
          message: t('Model loading failed. Please try again.'),
        }))
        handleServerError(error, t('Model loading failed. Please try again.'))
      }
      return
    }
    if (!models || !isCurrent(activePreset, requestId)) return
    if (models.length === 0) {
      updateFlow(activePreset, (state) => ({
        ...state,
        stage: 'created-no-model',
      }))
      return
    }
    const current = flowsRef.current[activePreset]
    if (!current.selectedModel || !models.includes(current.selectedModel)) {
      updateFlow(activePreset, (state) => ({ ...state, stage: 'select-model' }))
      return
    }
    if (autoOpen) {
      await fetchSecretAndOpen(activePreset, requestId, compatibility)
    }
  }

  const setModel = (key: string, value: string | null) => {
    if (!activePreset) return
    clearPendingLaunch()
    updateFlow(activePreset, (current) => ({
      ...current,
      stage:
        current.stage === 'launch-result' || current.stage === 'confirm-launch'
          ? 'ready-to-launch'
          : current.stage,
      keyAction:
        current.stage === 'created-key-error' ? current.keyAction : undefined,
      selectedModel: key === 'model' ? (value ?? '') : current.selectedModel,
      modelOverrides: { ...current.modelOverrides, [key]: value ?? '' },
    }))
  }

  const copyKey = async () => {
    if (!activePreset || !flow.tokenId || !isSameIdentity()) return
    const requestId = ++requestRef.current
    cancelledRef.current = false
    updateFlow(activePreset, (state) => ({ ...state, keyAction: 'copy' }))
    const secret = await readSecret(activePreset, requestId)
    if (secret && isCurrent(activePreset, requestId)) {
      const copied = await copyToClipboard(secret)
      if (copied) {
        toast.success(t('Copied'))
        if (
          flow.stage === 'created-key-error' &&
          isCurrent(activePreset, requestId)
        ) {
          updateFlow(activePreset, (state) => ({
            ...state,
            stage: 'ready-to-launch',
            message: undefined,
          }))
        }
      } else toast.error(t('Failed to copy'))
    }
  }

  const modelOptions = flow.models.map((model) => ({
    value: model,
    label: model,
  }))
  const modelFields = [{ key: 'model', label: 'Primary Model', required: true }]
  if (config.app === 'claude') modelFields.push(...CLAUDE_MODEL_FIELDS)
  const showModelFields = flow.models.length > 0 && flow.stage !== 'prepare'
  const canOpen = Boolean(flow.tokenId && flow.selectedModel && !flow.message)
  const isCreating =
    flow.stage === 'creating' ||
    flow.stage === 'loading-models' ||
    flow.stage === 'reading-key'
  const title = activePreset
    ? `${t('Configure')} ${config.tool}`
    : t('Configure')
  let createBlockedMessage: string | null = null
  if (!canCreate) {
    if (contract.loading) {
      createBlockedMessage = t('Checking compatibility...')
    } else if (
      !contract.contract?.capabilities.includes('token_create_result_id')
    ) {
      createBlockedMessage = t(
        'This server cannot create a guided API key yet. Please retry later.'
      )
    } else if (groupsQuery.isPending) {
      createBlockedMessage = t('Loading...')
    } else if (groupsQuery.isError) {
      createBlockedMessage = t('Failed to load groups')
    } else {
      createBlockedMessage = t('No groups available')
    }
  }

  return (
    <Dialog
      open={Boolean(activePreset)}
      onOpenChange={(open) => {
        if (!open) close()
      }}
      title={title}
      description={t('Create a dedicated API key and configure your client.')}
      contentClassName='sm:max-w-[474px]'
      footer={
        activePreset ? (
          <>
            <Button variant='outline' onClick={close}>
              {flow.stage === 'launch-result' ? t('Close') : t('Cancel')}
            </Button>
            <QuickSetupAction
              flow={flow}
              canCreate={canCreate}
              canOpen={canOpen}
              isCreating={isCreating}
              onCreate={create}
              onOpen={openExisting}
              onClose={close}
            />
          </>
        ) : null
      }
    >
      {activePreset ? (
        <div className='space-y-4'>
          {createBlockedMessage && (
            <Alert variant='destructive'>
              <AlertDescription>{createBlockedMessage}</AlertDescription>
            </Alert>
          )}
          <div className='bg-muted rounded-lg p-3 text-sm'>
            <div className='grid grid-cols-[auto_1fr] gap-x-3 gap-y-1'>
              <span className='text-muted-foreground'>{t('Key name')}</span>
              <span>{config.groupLabel}</span>
              <span className='text-muted-foreground'>{t('Group')}</span>
              <span>{config.groupLabel}</span>
              <span className='text-muted-foreground'>{t('Quota')}</span>
              <span>{t('No separate key quota limit')}</span>
              <span className='text-muted-foreground'>{t('Validity')}</span>
              <span>{t('Long-term, can be disabled anytime')}</span>
            </div>
          </div>
          {flow.stage === 'prepare' && (
            <>
              <p className='text-muted-foreground text-sm'>
                {t(
                  'Install and open CC Switch and {{tool}} before continuing.',
                  {
                    tool: config.tool,
                  }
                )}
              </p>
              <div className='flex flex-wrap gap-2'>
                {installTools.map((tool) => (
                  <Button
                    key={tool.id}
                    variant='outline'
                    size='sm'
                    render={
                      <a
                        href={tool.officialUrl}
                        target='_blank'
                        rel='noopener noreferrer'
                      />
                    }
                  >
                    {t('Install {{name}}', { name: t(tool.nameKey) })}
                    <ArrowUpRight data-icon='inline-end' />
                  </Button>
                ))}
              </div>
              <label className='flex items-start gap-2 text-sm'>
                <Checkbox
                  checked={flow.readyConfirmed}
                  onCheckedChange={(checked) =>
                    updateFlow(activePreset, (current) => ({
                      ...current,
                      readyConfirmed: checked === true,
                    }))
                  }
                />
                <span>{t('I have installed and opened CC Switch')}</span>
              </label>
              <Button
                variant='link'
                className='h-auto p-0'
                onClick={() =>
                  updateFlow(activePreset, (current) => ({
                    ...current,
                    stage: 'manual-before-create',
                  }))
                }
              >
                {t('I want to configure manually')}
              </Button>
            </>
          )}
          {isCreating && (
            <p aria-live='polite'>
              {flow.stage === 'creating'
                ? t('Creating API key...')
                : t('Loading...')}
            </p>
          )}
          {flow.stage === 'confirm-launch' && (
            <p role='status'>
              {t('Your key is ready. Click Open CC Switch to continue.')}
            </p>
          )}
          {flow.stage === 'launch-result' && flow.launch && (
            <CCSwitchLaunchFeedback
              result={flow.launch}
              endpoint={getCCSwitchEndpoint(config.app)}
              disabled={!canOpen}
              onCompatibility={() => void openExisting(true, true)}
              onCopy={copyKey}
            />
          )}
          {flow.message && (
            <Alert variant='destructive'>
              <AlertDescription>{flow.message}</AlertDescription>
            </Alert>
          )}
          {flow.stage === 'created-unknown' && (
            <p className='text-muted-foreground text-sm'>
              {t('Do not create another key until you check API Keys.')}
            </p>
          )}
          {showModelFields && (
            <div className='space-y-3'>
              {modelFields.map((field) => (
                <div key={field.key} className='space-y-1'>
                  <Label
                    htmlFor={`quick-setup-${field.key}`}
                    required={field.required}
                  >
                    {t(field.label)}
                  </Label>
                  <Combobox
                    disabled={isCreating}
                    id={`quick-setup-${field.key}`}
                    aria-label={t(field.label)}
                    options={modelOptions}
                    value={
                      field.key === 'model'
                        ? flow.selectedModel
                        : (flow.modelOverrides[field.key] ?? '')
                    }
                    onValueChange={(value) => setModel(field.key, value)}
                    placeholder={t('Select a model')}
                    emptyText={t('No models found')}
                  />
                </div>
              ))}
            </div>
          )}
          {flow.stage === 'created-no-model' && (
            <div className='space-y-2'>
              <p className='text-muted-foreground text-sm'>
                {t('No models are available for this API key yet.')}
              </p>
              <Button
                type='button'
                variant='outline'
                size='sm'
                onClick={() => void openExisting(false)}
              >
                {t('Retry')}
              </Button>
            </div>
          )}
          {flow.stage === 'created-model-error' && (
            <Button
              type='button'
              variant='outline'
              size='sm'
              onClick={() => void openExisting(false)}
            >
              {t('Retry')}
            </Button>
          )}
          {flow.stage === 'created-key-error' && (
            <Button
              type='button'
              variant='outline'
              size='sm'
              onClick={() => {
                if (flow.keyAction === 'copy') void copyKey()
                else void openExisting(true, flow.keyAction === 'compatibility')
              }}
            >
              {t('Retry')}
            </Button>
          )}
          {flow.tokenId &&
            !isCreating &&
            flow.stage !== 'confirm-launch' &&
            flow.stage !== 'launch-result' && (
              <div className='space-y-2'>
                <Label>{t('API Key')}</Label>
                <div className='flex gap-2'>
                  <code className='bg-muted min-w-0 flex-1 truncate rounded p-2 text-xs'>
                    {t('Copy only when needed')}
                  </code>
                  <Button
                    variant='outline'
                    size='sm'
                    onClick={() => void copyKey()}
                  >
                    {t('Copy')}
                  </Button>
                </div>
              </div>
            )}
          {flow.tokenId && flow.stage !== 'launch-result' && (
            <div className='bg-muted/40 space-y-2 rounded-lg p-3 text-xs'>
              <div className='space-y-1'>
                <span className='text-muted-foreground block'>
                  {t('API endpoint')}
                </span>
                <code className='bg-background block overflow-x-auto rounded px-2 py-1 font-mono break-all'>
                  {getCCSwitchEndpoint(config.app)}
                </code>
              </div>
              <p className='text-muted-foreground'>
                {t(
                  'Choose a model from the list above. The endpoint and model must match the client you are configuring.'
                )}
              </p>
              <p className='text-muted-foreground'>
                {t(
                  'Keep your API key private. Do not share it or include it in screenshots.'
                )}
              </p>
            </div>
          )}
          {flow.tokenId && (
            <Button
              variant='link'
              size='sm'
              className='h-auto px-0'
              render={<Link to='/keys' onClick={close} />}
            >
              {t('Manage API keys')}
              <span aria-hidden='true'>↗</span>
            </Button>
          )}
        </div>
      ) : null}
    </Dialog>
  )
}
