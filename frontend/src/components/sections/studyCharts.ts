// InteractiveCharts presets for the EduWork dashboard. Pure data builders so
// node --test can exercise them without React.

export interface ReviewItemLike {
  id: string
  title?: string
  state: { due_at: string; stability: number; reps?: number }
}

export interface ReviewSummaryLike {
  total: number
  due: number
  today_due: number
  mastered: number
  mastery: number
  items: ReviewItemLike[]
}

export interface StudyChartDefinition {
  type: 'chart.bar' | 'chart.line'
  title: string
  props: Record<string, unknown>
}

/** How many cards are mastered versus still being learned. */
export function masteryPreset(summary: ReviewSummaryLike): StudyChartDefinition | null {
  if (summary.total <= 0) return null
  const mastered = Math.max(0, Math.min(summary.total, Math.round(summary.mastered)))
  const learning = summary.total - mastered
  return {
    type: 'chart.bar',
    title: '掌握度分布',
    props: {
      title: '掌握度分布',
      categories: ['已掌握', '复习中'],
      series: [{ name: '卡片数', values: [mastered, learning] }],
    },
  }
}

/** How many cards come due on each of the next seven local days. Overdue
 *  cards land on day 0 so the chart never hides a backlog. */
export function forecastPreset(items: ReviewItemLike[], now: Date = new Date()): StudyChartDefinition | null {
  if (!items.length) return null
  const start = new Date(now.getFullYear(), now.getMonth(), now.getDate())
  const counts = new Array<number>(7).fill(0)
  let placed = 0
  for (const item of items) {
    const at = new Date(item.state.due_at)
    if (!Number.isFinite(at.getTime())) continue
    const due = new Date(at.getFullYear(), at.getMonth(), at.getDate())
    const offset = Math.round((due.getTime() - start.getTime()) / 86400000)
    if (offset < 0) { counts[0] = (counts[0] ?? 0) + 1; placed += 1 } else if (offset < 7) { counts[offset] = (counts[offset] ?? 0) + 1; placed += 1 }
  }
  if (!placed) return null
  return {
    type: 'chart.line',
    title: '未来 7 天到期',
    props: {
      title: '未来 7 天到期',
      x_label: '天',
      y_label: '张',
      source: {
        kind: 'samples',
        series: [{ name: '到期卡片', points: counts.map((y, x) => ({ x, y })) }],
      },
    },
  }
}
