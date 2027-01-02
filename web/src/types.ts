export type ItemType = 'word' | 'phrase' | 'pattern'
export type ItemStatus = 'new' | 'learning' | 'mastered'
export type Grade = 'unknown' | 'fuzzy' | 'know'

export interface SchedState {
  status: ItemStatus
  ease: number
  interval: number
  repetitions: number
  lapses: number
}

export interface Sentence {
  id: number
  text: string
  translation?: string
  source?: string
  created_at: string
}

/** 学习卡片上显示的例句：服务端从该词全部例句里随机挑的一句 */
export type ShownExample = Sentence & { match?: string }

export interface Example {
  id: number
  item_id: number
  sentence_id: number
  text: string
  translation?: string
  source?: string
  /** 表达在这句里的实际形式，与 expression 不同时才有 */
  match?: string
}

export interface Item {
  id: number
  language: string
  type: ItemType
  expression: string
  meaning: string
  ipa?: string
  note?: string
  tags?: string
  status: ItemStatus
  ease: number
  interval: number
  repetitions: number
  lapses: number
  due?: string
  last_reviewed?: string
  review_count: number
  sentence?: Sentence | null
  /** 表达在主例句里的实际形式（如 ended up ↔ end up），高亮用 */
  sentence_match?: string
  again_today: boolean
  remain_today: number
  examples?: Example[] | null
  created_at: string
  updated_at: string
}

export interface Preview {
  know: string
  fuzzy: string
  unknown: string
}

export interface SessionItem extends Item {
  kind: 'review' | 'new'
  first: boolean
  preview: Preview
}

/** POST /api/review 的响应。gap：当天还要再来的词插回队列时中间隔几张别的词，服务端按长期算法算好 */
export interface ReviewResponse {
  item: Item
  log_id: number
  again: boolean
  gap: number
  preview: Preview
  example?: ShownExample | null
}

export interface LastLog {
  id: number
  item_id: number
  grade: Grade
}

export interface Session {
  today: string
  reviews: number
  new: number
  items: SessionItem[]
  /** 今天已作答次数（含答错后再答）——重新打开后进度得以延续 */
  done: number
  grades: Record<Grade, number>
  last_log?: LastLog
}

export interface DayCount {
  date: string
  count: number
}

export interface DayGrades {
  date: string
  know: number
  fuzzy: number
  unknown: number
}

export interface Dashboard {
  today: string
  total: number
  new: number
  learning: number
  mastered: number
  due_today: number
  daily_total: number
  left_today: number
  distinct_today: number
  new_today: number
  new_learned_today: number
  done_today: number
  streak: number
  reviewed_today: boolean
  queue: number
  forecast: DayCount[]
  daily: DayCount[]
}

export interface SchedConfig {
  default_ease: number
  min_ease: number
  max_ease: number
  first_interval: number
  second_factor: number
  fuzzy_factor: number
  max_interval: number
  relearn_steps: number
}

export interface Settings {
  daily_total: number
  daily_new: number
  daily_review: number
  sched: SchedConfig
}

export interface ReviewLog {
  id: number
  item_id: number
  grade: Grade
  before: SchedState
  after: SchedState
  due_before: string
  due_after: string
  reviewed_at: string
}

export interface Stats {
  dashboard: Dashboard
  by_type: Record<string, number>
  by_status: Record<string, number>
  by_language: Record<string, number>
  mature: number
  young: number
  avg_ease: number
  total_reviews: number
  grades_30: Record<string, number>
  daily_grades: DayGrades[]
  ease_histogram: number[]
  interval_histogram: number[]
  top_lapses: Item[]
}

export interface ItemInput {
  language?: string
  type: ItemType
  expression: string
  meaning: string
  ipa?: string
  note?: string
  tags?: string
  /** 表达在这句里的实际形式（表达本身在句中找不到时才需要） */
  match?: string
  /** 跳过该条的取自原句校验 */
  force?: boolean
}

/** POST /api/items 的请求体：一句一个对象，items 只从该句提取 */
export interface Payload {
  sentences: { text?: string; translation?: string; source?: string; items: ItemInput[] }[]
}

export interface PrefNote {
  at: string
  text: string
}

/** AI 在对话中逐步形成的记录偏好 */
export interface Preferences {
  onboarded: boolean
  auto_record: boolean
  difficulty: string
  goal: string
  max_per_sentence: number
  focus: string[]
  topics: string[]
  avoid: string[]
  languages: string[]
  notes: PrefNote[]
  updated_at: string
}
