/** 记忆持久度 0~1（与 sched.go 的 Strength 同一个公式） */
export function strength(interval: number): number {
  return 1 - Math.exp(-interval / 60)
}

/** 遗忘曲线：间隔 interval 的词，t 天后的保持率。以"到期日保持率 90%"反推稳定度 */
export function retention(interval: number, t: number): number {
  const s = interval > 0 ? interval / 0.10536 : 1
  return Math.exp(-t / s)
}
