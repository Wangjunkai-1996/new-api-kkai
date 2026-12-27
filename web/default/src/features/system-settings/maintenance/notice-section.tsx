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
import { zodResolver } from '@hookform/resolvers/zod'
import { useEffect, useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import * as z from 'zod'

import { Form } from '@/components/ui/form'
import { serializeNotice, splitNotice } from '@/lib/announcement-images'

import { AnnouncementComposer } from '../components/announcement-composer'
import { SettingsForm } from '../components/settings-form-layout'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { SettingsSection } from '../components/settings-section'
import { useUpdateOption } from '../hooks/use-update-option'

const noticeSchema = z.object({
  content: z.string(),
  images: z.array(z.string()),
})

type NoticeFormValues = z.infer<typeof noticeSchema>

type NoticeSectionProps = {
  defaultValue: string
}

export function NoticeSection({ defaultValue }: NoticeSectionProps) {
  const { t } = useTranslation()
  const [uploading, setUploading] = useState(false)
  const updateOption = useUpdateOption()
  const form = useForm<NoticeFormValues>({
    resolver: zodResolver(noticeSchema),
    defaultValues: splitNotice(defaultValue ?? ''),
  })

  useEffect(() => {
    form.reset(splitNotice(defaultValue ?? ''))
  }, [defaultValue, form])

  const onSubmit = (values: NoticeFormValues) => {
    if (uploading || updateOption.isPending) return
    const normalized = serializeNotice(values.content, values.images)
    if (normalized === (defaultValue ?? '')) {
      return
    }
    updateOption.mutate({
      key: 'Notice',
      value: normalized,
    })
  }

  return (
    <SettingsSection title={t('System Notice')}>
      <Form {...form}>
        <SettingsForm onSubmit={form.handleSubmit(onSubmit)}>
          <SettingsPageFormActions
            onSave={form.handleSubmit(onSubmit)}
            isSaveDisabled={uploading || !form.formState.isDirty}
            isSaving={updateOption.isPending}
            saveLabel='Save notice'
          />
          <AnnouncementComposer
            onBusy={setUploading}
            disabled={updateOption.isPending}
          />
        </SettingsForm>
      </Form>
    </SettingsSection>
  )
}
