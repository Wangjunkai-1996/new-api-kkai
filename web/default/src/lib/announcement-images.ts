export const announcementImageUrl = /^\/api\/notice\/images\/[a-f0-9]{64}\.jpg$/
export const maxAnnouncementImages = 3

// Keep Notice readable by clients that only support Markdown. Only detach
// the trailing gallery emitted here, leaving hand-authored inline images alone.
export function splitNotice(notice: string) {
  const images: string[] = []
  let content = notice
  while (images.length < maxAnnouncementImages) {
    const match = /(?:^|\n\n)!\[\]\(([^()\s]+)\)$/.exec(content)
    if (!match || !announcementImageUrl.test(match[1])) break
    images.unshift(match[1])
    content = content.slice(0, match.index)
  }
  return { content, images }
}

export function serializeNotice(content: string, images: string[]) {
  return [content, ...images.map((url) => `![](${url})`)]
    .filter(Boolean)
    .join('\n\n')
}
