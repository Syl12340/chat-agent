// Voice entry: the Android WebView bridge first, then the browser Web Speech
// API. Environments with neither hide the microphone button entirely.

export type VoiceMode = 'native' | 'web' | 'none'

export function resolveVoiceMode(input: { native: boolean; webSpeech: boolean }): VoiceMode {
  if (input.native) return 'native'
  if (input.webSpeech) return 'web'
  return 'none'
}

interface SpeechResultAlternative { transcript?: string }
interface SpeechResult { [index: number]: SpeechResultAlternative | undefined; length?: number }
interface SpeechResultList { [index: number]: SpeechResult | undefined; length: number }
interface SpeechRecognitionEventLike { results: SpeechResultList }
interface SpeechRecognitionErrorLike { error?: string }
interface SpeechRecognitionLike {
  lang: string
  interimResults: boolean
  continuous: boolean
  maxAlternatives?: number
  onresult: ((event: SpeechRecognitionEventLike) => void) | null
  onerror: ((event: SpeechRecognitionErrorLike) => void) | null
  onend: (() => void) | null
  start: () => void
  stop: () => void
}
type SpeechRecognitionCtor = new () => SpeechRecognitionLike

interface SpeechScope {
  SpeechRecognition?: unknown
  webkitSpeechRecognition?: unknown
  navigator?: { language?: string }
}

export function webSpeechAvailable(scope?: unknown): boolean {
  const host = (scope ?? (typeof window !== 'undefined' ? window : undefined)) as SpeechScope | undefined
  return Boolean(host && (host.SpeechRecognition || host.webkitSpeechRecognition))
}

export interface VoiceSession { stop: () => void }

export function startWebSpeech(handlers: {
  onText: (text: string) => void
  onEnd?: () => void
  onError?: (message: string) => void
}, scope?: unknown): VoiceSession | null {
  const host = (scope ?? (typeof window !== 'undefined' ? window : undefined)) as SpeechScope | undefined
  const Ctor = host && (host.SpeechRecognition || host.webkitSpeechRecognition) as SpeechRecognitionCtor | undefined
  if (!Ctor) return null
  let recognition: SpeechRecognitionLike
  try {
    recognition = new Ctor()
  } catch {
    return null
  }
  recognition.lang = host?.navigator?.language || 'zh-CN'
  recognition.interimResults = false
  recognition.continuous = false
  recognition.maxAlternatives = 1
  let finished = false
  recognition.onresult = event => {
    for (let i = event.results.length - 1; i >= 0; i--) {
      const transcript = event.results[i]?.[0]?.transcript
      if (transcript && transcript.trim()) {
        handlers.onText(transcript.trim())
        break
      }
    }
  }
  recognition.onerror = event => {
    const code = event?.error || ''
    if (code === 'aborted') return
    handlers.onError?.(
      code === 'not-allowed' || code === 'service-not-allowed'
        ? '麦克风权限未开启，请在浏览器设置里允许后重试。'
        : '语音识别未成功，请改用键盘语音输入。',
    )
  }
  recognition.onend = () => {
    finished = true
    handlers.onEnd?.()
  }
  try {
    recognition.start()
  } catch {
    return null
  }
  return {
    stop: () => {
      if (finished) return
      try { recognition.stop() } catch { /* the engine may have ended already */ }
    },
  }
}
