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
import { AlertCircle, Plus, Trash2, Save } from 'lucide-react'
import { lazy, Suspense, useMemo, useState } from 'react'
import { useForm, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import * as z from 'zod'

import { StaticDataTable } from '@/components/data-table/static/static-data-table'
import { StaticRowActions } from '@/components/data-table/static/static-row-actions'
import { DateTimePicker } from '@/components/datetime-picker'
import { Dialog } from '@/components/dialog'
import { StatusBadge } from '@/components/status-badge'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Form,
  FormControl,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { toIntlLocale } from '@/i18n/languages'
import {
  announcementImageUrl,
  maxAnnouncementImages,
} from '@/lib/announcement-images'
import dayjs from '@/lib/dayjs'
import { formatTimestampRelative } from '@/lib/format'

import { AnnouncementComposer } from '../components/announcement-composer'
import {
  SettingsControlGroup,
  SettingsSwitchField,
} from '../components/settings-form-layout'
import { SettingsSection } from '../components/settings-section'
import { useUpdateOption } from '../hooks/use-update-option'

type Announcement = {
  id: number
  notificationId?: string
  title?: string
  popupDays?: number
  content: string
  publishDate: string
  type: 'default' | 'ongoing' | 'success' | 'warning' | 'error'
  extra?: string
  images?: string[]
}

type AnnouncementsSectionProps = {
  enabled: boolean
  data: string
}

const announcementSchema = z.object({
  title: z.string().trim().max(80),
  showPopup: z.boolean(),
  popupDays: z.number(),
  notifyAgain: z.boolean(),
  content: z
    .string()
    .refine((text) => text.trim().length > 0, 'Content is required')
    .min(1, 'Content is required')
    .max(500, 'Content must be less than 500 characters'),
  publishDate: z.string().min(1, 'Publish date is required'),
  type: z.enum(['default', 'ongoing', 'success', 'warning', 'error']),
  images: z
    .array(z.string().regex(announcementImageUrl))
    .max(maxAnnouncementImages),
  extra: z
    .string()
    .max(100, 'Extra must be less than 100 characters')
    .optional(),
})

type AnnouncementFormValues = z.infer<typeof announcementSchema>

const ANNOUNCEMENT_FORM_ID = 'announcement-form'
const AnnouncementPopup = lazy(() => import('@/components/announcement-popup'))
const popupDurations = [1, 3, 7, 14, 30, 0]

const typeOptions = [
  {
    value: 'default',
    label: 'Default',
    color: 'bg-gray-500',
    badgeVariant: 'neutral' as const,
  },
  {
    value: 'ongoing',
    label: 'Ongoing',
    color: 'bg-blue-500',
    badgeVariant: 'info' as const,
  },
  {
    value: 'success',
    label: 'Success',
    color: 'bg-green-500',
    badgeVariant: 'success' as const,
  },
  {
    value: 'warning',
    label: 'Warning',
    color: 'bg-orange-500',
    badgeVariant: 'warning' as const,
  },
  {
    value: 'error',
    label: 'Error',
    color: 'bg-red-500',
    badgeVariant: 'danger' as const,
  },
]

export function AnnouncementsSection({
  enabled,
  data,
}: AnnouncementsSectionProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const updateOption = useUpdateOption()
  const savedItems = useMemo<Announcement[]>(() => {
    try {
      const parsed = JSON.parse(data || '[]')
      return Array.isArray(parsed)
        ? parsed.map((item, index) => ({ ...item, id: item.id || index + 1 }))
        : []
    } catch {
      return []
    }
  }, [data])
  const [announcements, setAnnouncements] = useState(savedItems)
  const [isEnabled, setIsEnabled] = useState(enabled)
  const [hasChanges, setHasChanges] = useState(false)
  const [selectedIds, setSelectedIds] = useState<number[]>([])
  const [uploading, setUploading] = useState(false)
  const [showDialog, setShowDialog] = useState(false)
  const [preview, setPreview] = useState<AnnouncementFormValues | null>(null)
  const [showDeleteDialog, setShowDeleteDialog] = useState(false)
  const [editingAnnouncement, setEditingAnnouncement] =
    useState<Announcement | null>(null)
  const [deleteTarget, setDeleteTarget] = useState<'single' | 'batch'>('single')

  const form = useForm<AnnouncementFormValues>({
    resolver: zodResolver(announcementSchema),
    defaultValues: {
      title: '',
      showPopup: true,
      popupDays: 7,
      notifyAgain: false,
      content: '',
      publishDate: new Date().toISOString(),
      type: 'default',
      extra: '',
      images: [],
    },
  })
  const [showPopup, notifyAgain] = useWatch({
    control: form.control,
    name: ['showPopup', 'notifyAgain'],
  })
  const durations = popupDurations.map((value) => {
    let label = t('{{days}} days after publication', { days: value })
    if (value === 1) label = t('1 day after publication')
    if (value === 0) label = t('Never expires')
    return { value, label }
  })

  const [previousData, setPreviousData] = useState(data)
  if (previousData !== data) {
    setPreviousData(data)
    setAnnouncements(savedItems)
  }
  const [previousEnabled, setPreviousEnabled] = useState(enabled)
  if (previousEnabled !== enabled) {
    setPreviousEnabled(enabled)
    setIsEnabled(enabled)
  }

  const handleToggleEnabled = (checked: boolean) => {
    updateOption.mutate(
      {
        key: 'console_setting.announcements_enabled',
        value: checked,
      },
      { onSuccess: () => setIsEnabled(checked) }
    )
  }

  const handleAdd = () => {
    setEditingAnnouncement(null)
    form.reset({
      title: '',
      showPopup: true,
      popupDays: 7,
      notifyAgain: false,
      content: '',
      publishDate: new Date().toISOString(),
      type: 'default',
      extra: '',
      images: [],
    })
    setShowDialog(true)
  }

  const handleEdit = (announcement: Announcement) => {
    setEditingAnnouncement(announcement)
    form.reset({
      title: announcement.title ?? '',
      showPopup: announcement.popupDays != null,
      popupDays: announcement.popupDays ?? 7,
      notifyAgain: false,
      content: announcement.content,
      publishDate: announcement.publishDate,
      type: announcement.type ?? 'default',
      extra: announcement.extra || '',
      images: Array.isArray(announcement.images) ? announcement.images : [],
    })
    setShowDialog(true)
  }

  const handleDelete = (announcement: Announcement) => {
    setEditingAnnouncement(announcement)
    setDeleteTarget('single')
    setShowDeleteDialog(true)
  }

  const handleBatchDelete = () => {
    if (selectedIds.length === 0) {
      toast.error(t('Please select items to delete'))
      return
    }
    setDeleteTarget('batch')
    setShowDeleteDialog(true)
  }

  const confirmDelete = () => {
    if (deleteTarget === 'single' && editingAnnouncement) {
      setAnnouncements((prev) =>
        prev.filter((item) => item.id !== editingAnnouncement.id)
      )
      setHasChanges(true)
      toast.success(t('Announcement deleted. Click "Save Settings" to apply.'))
    } else if (deleteTarget === 'batch') {
      setAnnouncements((prev) =>
        prev.filter((item) => !selectedIds.includes(item.id))
      )
      setSelectedIds([])
      setHasChanges(true)
      toast.success(
        t('{{count}} announcements deleted. Click "Save Settings" to apply.', {
          count: selectedIds.length,
        })
      )
    }
    setShowDeleteDialog(false)
    setEditingAnnouncement(null)
  }

  const handleSubmitForm = (values: AnnouncementFormValues) => {
    if (uploading) return
    const {
      title,
      showPopup: enabled,
      popupDays,
      notifyAgain: repeat,
      ...draft
    } = values
    const resend = enabled && repeat
    const now = new Date()
    const changes = {
      ...draft,
      title: title || undefined,
      popupDays: enabled ? popupDays : undefined,
      notificationId:
        !editingAnnouncement ||
        resend ||
        (enabled && !editingAnnouncement.notificationId)
          ? crypto.randomUUID()
          : editingAnnouncement.notificationId,
      publishDate:
        resend && Date.parse(draft.publishDate) < now.getTime()
          ? now.toISOString()
          : draft.publishDate,
    }
    if (editingAnnouncement) {
      setAnnouncements((prev) =>
        prev.map((item) =>
          item.id === editingAnnouncement.id ? { ...item, ...changes } : item
        )
      )
      toast.success(t('Announcement updated. Click "Save Settings" to apply.'))
    } else {
      const newId = Math.max(...announcements.map((item) => item.id), 0) + 1
      setAnnouncements((prev) => [...prev, { id: newId, ...changes }])
      toast.success(t('Announcement added. Click "Save Settings" to apply.'))
    }
    setHasChanges(true)
    setShowDialog(false)
  }

  const handleSaveAll = () => {
    updateOption.mutate(
      {
        key: 'console_setting.announcements',
        value: JSON.stringify(announcements),
      },
      { onSuccess: () => setHasChanges(false) }
    )
  }

  const toggleSelectAll = (checked: boolean) => {
    setSelectedIds(checked ? announcements.map((item) => item.id) : [])
  }

  const toggleSelectOne = (id: number, checked: boolean) => {
    setSelectedIds((prev) =>
      checked ? [...prev, id] : prev.filter((item) => item !== id)
    )
  }

  const sortedAnnouncements = useMemo(() => {
    return [...announcements].sort((a, b) => {
      return (
        new Date(b.publishDate).getTime() - new Date(a.publishDate).getTime()
      )
    })
  }, [announcements])

  return (
    <SettingsSection title={t('Announcements')}>
      <div className='space-y-4'>
        <div className='flex flex-wrap items-center justify-between gap-2'>
          <div className='flex flex-wrap items-center gap-2'>
            <Button
              onClick={handleAdd}
              size='sm'
              variant={hasChanges ? 'outline' : 'default'}
              disabled={updateOption.isPending}
            >
              <Plus className='mr-2 h-4 w-4' />
              {t('Add Announcement')}
            </Button>
            {selectedIds.length > 0 && (
              <Button
                onClick={handleBatchDelete}
                size='sm'
                variant='destructive'
                disabled={updateOption.isPending}
              >
                <Trash2 className='mr-2 h-4 w-4' />
                {t('Delete (')}
                {selectedIds.length})
              </Button>
            )}
          </div>
          <SettingsSwitchField
            disabled={updateOption.isPending}
            checked={isEnabled}
            onCheckedChange={handleToggleEnabled}
            label={t('Enabled')}
            className='py-0'
          />
        </div>

        {hasChanges && (
          <div className='bg-muted/70 flex flex-wrap items-center justify-between gap-3 rounded-xl px-4 py-2.5'>
            <span
              className='flex items-center gap-2 text-sm font-medium'
              role='status'
            >
              <AlertCircle className='text-warning size-4' aria-hidden />
              {t('Unsaved changes')}
            </span>
            <Button onClick={handleSaveAll} disabled={updateOption.isPending}>
              <Save aria-hidden />
              {updateOption.isPending ? t('Saving...') : t('Save Settings')}
            </Button>
          </div>
        )}
        <StaticDataTable
          data={sortedAnnouncements}
          getRowKey={(announcement) => announcement.id}
          emptyContent={t(
            'No announcements yet. Click "Add Announcement" to create one.'
          )}
          columns={[
            {
              id: 'select',
              header: (
                <Checkbox
                  checked={
                    selectedIds.length === announcements.length &&
                    announcements.length > 0
                  }
                  onCheckedChange={toggleSelectAll}
                />
              ),
              className: 'w-12',
              cell: (announcement) => (
                <Checkbox
                  checked={selectedIds.includes(announcement.id)}
                  onCheckedChange={(checked) =>
                    toggleSelectOne(announcement.id, checked as boolean)
                  }
                />
              ),
            },
            {
              id: 'content',
              header: t('Content'),
              cellClassName: 'max-w-xs truncate',
              cell: (announcement) => (
                <div className='flex items-center gap-2'>
                  {announcement.images?.[0] &&
                    announcementImageUrl.test(announcement.images[0]) && (
                      <img
                        alt=''
                        src={announcement.images[0]}
                        loading='lazy'
                        className='size-9 shrink-0 rounded-md object-cover'
                      />
                    )}
                  <span className='truncate'>
                    {announcement.title || announcement.content}
                  </span>
                </div>
              ),
            },
            {
              id: 'publish-date',
              header: t('Publish Date'),
              cell: (announcement) => (
                <div className='flex flex-col gap-1'>
                  <span className='text-sm font-medium'>
                    {formatTimestampRelative(
                      new Date(announcement.publishDate).getTime(),
                      'milliseconds',
                      locale
                    )}
                  </span>
                  <span className='text-muted-foreground text-xs'>
                    {dayjs(announcement.publishDate).format(
                      'YYYY-MM-DD HH:mm:ss'
                    )}
                  </span>
                </div>
              ),
            },
            {
              id: 'type',
              header: t('Type'),
              cell: (announcement) => (
                <StatusBadge
                  label={t(
                    typeOptions.find((opt) => opt.value === announcement.type)
                      ?.label ?? 'Default'
                  )}
                  variant={
                    typeOptions.find((opt) => opt.value === announcement.type)
                      ?.badgeVariant ?? 'neutral'
                  }
                  copyable={false}
                />
              ),
            },
            {
              id: 'popup',
              header: t('Popup reminder'),
              cell: (announcement) =>
                durations.find(
                  (option) => option.value === announcement.popupDays
                )?.label ?? t('Off'),
            },
            {
              id: 'extra',
              header: t('Extra'),
              cellClassName: 'text-muted-foreground max-w-xs truncate',
              cell: (announcement) => announcement.extra || '-',
            },
            {
              id: 'actions',
              header: t('Actions'),
              cell: (announcement) => (
                <StaticRowActions
                  editLabel={t('Edit')}
                  deleteLabel={t('Delete')}
                  menuLabel={t('Open menu')}
                  onEdit={() => handleEdit(announcement)}
                  onDelete={() => handleDelete(announcement)}
                  editDisabled={updateOption.isPending}
                  deleteDisabled={updateOption.isPending}
                />
              ),
            },
          ]}
        />
      </div>

      <Dialog
        open={showDialog}
        onOpenChange={setShowDialog}
        title={
          editingAnnouncement ? t('Edit Announcement') : t('Add Announcement')
        }
        contentClassName='gap-3 sm:max-w-2xl'
        footerClassName='flex-row justify-end p-3 sm:p-4'
        contentHeight='auto'
        bodyClassName='space-y-4'
        footer={
          <>
            <Button
              type='button'
              variant='outline'
              onClick={() => setShowDialog(false)}
            >
              {t('Cancel')}
            </Button>
            <Button
              type='submit'
              form={ANNOUNCEMENT_FORM_ID}
              disabled={uploading}
            >
              {editingAnnouncement ? t('Update') : t('Add')}
            </Button>
          </>
        }
      >
        <Form {...form}>
          <form
            id={ANNOUNCEMENT_FORM_ID}
            onSubmit={form.handleSubmit(handleSubmitForm)}
            className='space-y-4'
          >
            <FormField
              control={form.control}
              name='title'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Announcement title (optional)')}</FormLabel>
                  <FormControl>
                    <Input
                      {...field}
                      maxLength={80}
                      placeholder={t(
                        'Defaults to the first line of the announcement'
                      )}
                    />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
            {showDialog && (
              <AnnouncementComposer timeline onBusy={setUploading} />
            )}
            <div className='grid items-start gap-4 sm:grid-cols-[minmax(0,1fr)_auto]'>
              <FormField
                control={form.control}
                name='publishDate'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Publish Date')}</FormLabel>
                    <FormControl>
                      <DateTimePicker
                        className='max-[360px]:flex-wrap max-[360px]:[&>button:first-child]:basis-full max-[360px]:[&>input]:flex-1'
                        value={field.value ? new Date(field.value) : undefined}
                        onChange={(date) =>
                          field.onChange(date ? date.toISOString() : '')
                        }
                        placeholder={t('Select publish date')}
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='type'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Type')}</FormLabel>
                    <Select
                      items={typeOptions.map((option) => ({
                        value: option.value,
                        label: (
                          <div className='flex items-center gap-2'>
                            <div
                              className={`h-3 w-3 rounded-full ${option.color}`}
                            />
                            {t(option.label)}
                          </div>
                        ),
                      }))}
                      onValueChange={field.onChange}
                      value={field.value}
                    >
                      <FormControl>
                        <SelectTrigger className='w-full sm:min-w-32'>
                          <SelectValue
                            placeholder={t('Select announcement type')}
                          />
                        </SelectTrigger>
                      </FormControl>
                      <SelectContent alignItemWithTrigger={false}>
                        <SelectGroup>
                          {typeOptions.map((option) => (
                            <SelectItem key={option.value} value={option.value}>
                              <div className='flex items-center gap-2'>
                                <div
                                  className={`h-3 w-3 rounded-full ${option.color}`}
                                />
                                {t(option.label)}
                              </div>
                            </SelectItem>
                          ))}
                        </SelectGroup>
                      </SelectContent>
                    </Select>
                    <FormMessage />
                  </FormItem>
                )}
              />
            </div>
            <FormField
              control={form.control}
              name='extra'
              render={({ field }) => (
                <FormItem>
                  <div className='flex items-center justify-between'>
                    <FormLabel>{t('Extra Notes (Optional)')}</FormLabel>
                    <span className='text-muted-foreground text-xs tabular-nums'>
                      {field.value?.length ?? 0} / 100
                    </span>
                  </div>
                  <FormControl>
                    <Input
                      placeholder={t('Additional information')}
                      {...field}
                    />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
            <SettingsControlGroup>
              <SettingsSwitchField
                controlId='announcement-popup-enabled'
                label={t('Show a popup when visitors open the site')}
                checked={showPopup}
                onCheckedChange={(checked) =>
                  form.setValue('showPopup', checked)
                }
              />
              {showPopup && (
                <>
                  <div className='flex flex-wrap items-end gap-3'>
                    <FormField
                      control={form.control}
                      name='popupDays'
                      render={({ field }) => (
                        <FormItem className='min-w-0 flex-1'>
                          <FormLabel>{t('Popup duration')}</FormLabel>
                          <Select
                            items={durations}
                            value={field.value}
                            onValueChange={field.onChange}
                          >
                            <FormControl>
                              <SelectTrigger className='w-full'>
                                <SelectValue />
                              </SelectTrigger>
                            </FormControl>
                            <SelectContent alignItemWithTrigger={false}>
                              {durations.map((option) => (
                                <SelectItem
                                  key={option.value}
                                  value={option.value}
                                >
                                  {option.label}
                                </SelectItem>
                              ))}
                            </SelectContent>
                          </Select>
                        </FormItem>
                      )}
                    />
                    <Button
                      type='button'
                      variant='outline'
                      disabled={uploading}
                      onClick={form.handleSubmit((values) =>
                        setPreview(values)
                      )}
                    >
                      {t('Preview popup')}
                    </Button>
                  </div>
                  {editingAnnouncement && (
                    <SettingsSwitchField
                      controlId='announcement-notify-again'
                      label={t('Remind readers again')}
                      description={t(
                        'This resets read status and republishes past announcements now.'
                      )}
                      checked={notifyAgain}
                      onCheckedChange={(checked) =>
                        form.setValue('notifyAgain', checked)
                      }
                    />
                  )}
                </>
              )}
            </SettingsControlGroup>
          </form>
          {preview && (
            <Suspense fallback={null}>
              <AnnouncementPopup
                queue={[preview]}
                items={[preview]}
                receipts={{}}
                record={() => {}}
                onDone={() => setPreview(null)}
              />
            </Suspense>
          )}
        </Form>
      </Dialog>

      <AlertDialog open={showDeleteDialog} onOpenChange={setShowDeleteDialog}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t('Are you sure?')}</AlertDialogTitle>
            <AlertDialogDescription>
              {deleteTarget === 'single'
                ? t('This announcement will be removed from the list.')
                : t('{{count}} announcements will be removed from the list.', {
                    count: selectedIds.length,
                  })}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t('Cancel')}</AlertDialogCancel>
            <AlertDialogAction variant='destructive' onClick={confirmDelete}>
              {t('Delete')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </SettingsSection>
  )
}
