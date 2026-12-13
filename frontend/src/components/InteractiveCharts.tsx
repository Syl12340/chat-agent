import { useState, type ReactNode } from 'react'
import css from './InteractiveCharts.module.css'

type Fields = Record<string, unknown>
type Point = { x: number; y: number }
type Series = { name: string; points: Point[] }
const colors = ['var(--accent-primary)', '#cc7a32', '#269989', '#a475da']
const ink = (i: number) => colors[i % colors.length]!
const object = (x: unknown): x is Fields => !!x && typeof x === 'object' && !Array.isArray(x)
const numeric = (x: unknown): x is number => typeof x === 'number' && Number.isFinite(x) && Math.abs(x) <= 1e6
const point = (p: unknown): p is Point => object(p) && numeric(p.x) && numeric(p.y)
const label = (s: unknown, fallback = '') => typeof s === 'string' && s.trim() ? s.slice(0, 120) : fallback
const fmt = (v: number) => String(+v.toPrecision(4))
const xy = (p: Point) => '(' + fmt(p.x) + ', ' + fmt(p.y) + ')'

function flow(props: Fields) {
  if (!Array.isArray(props.nodes) || !props.nodes.length || props.nodes.length > 32 ||
      !Array.isArray(props.edges) || props.edges.length > 64) return null
  const labels = new Map<string, string>()
  const edges = new Map<string, Array<{ to: string; label: string }>>()
  for (const n of props.nodes) {
    if (!object(n) || !label(n.id) || !label(n.label) || labels.has(label(n.id))) return null
    labels.set(label(n.id), label(n.label))
  }
  for (const e of props.edges) {
    if (!object(e) || !labels.has(label(e.from)) || !labels.has(label(e.to))) return null
    const from = label(e.from)
    const list = edges.get(from) || []
    list.push({ to: labels.get(label(e.to))!, label: label(e.label) })
    edges.set(from, list)
  }
  return <ol className={css.flow}>{Array.from(labels, ([id, title]) =>
    <li key={id}><strong>{title}</strong>
      {edges.get(id)?.map((e, i) => <div key={i}><span>{e.label} → </span>{e.to}</div>)}
    </li>)}</ol>
}

function bars(props: Fields) {
  const { categories, series } = props
  if (!Array.isArray(categories) || !categories.length || categories.length > 32 ||
      !categories.every(c => label(c)) || !Array.isArray(series) || !series.length || series.length > 3) return null
  const data: Array<{ name: string; values: number[] }> = []
  for (const s of series) {
    if (!object(s) || !Array.isArray(s.values) || s.values.length !== categories.length || !s.values.every(numeric)) return null
    data.push({ name: label(s.name, '系列 ' + (data.length + 1)), values: s.values })
  }
  const all = data.flatMap(s => s.values)
  const low = Math.min(0, ...all)
  const span = Math.max(0, ...all) - low || 1
  return categories.map((cat, i) => <div key={i}><strong>{label(cat)}</strong>
    {data.map((item, j) => {
      const v = item.values[i]!
      return <div key={j} className={css.bar}><span>{item.name}</span>
        <div><i style={{ background: ink(j), left: (Math.min(0, v) - low) / span * 100 + '%', width: Math.abs(v) / span * 100 + '%' }} /></div>
        <output>{v}</output></div>
    })}</div>)
}

function plot(data: Series[], title: string, vector: boolean, fixedY = 0) {
  const all = data.flatMap(s => s.points)
  const xs = all.map(p => p.x), ys = all.map(p => p.y)
  let x0 = Math.min(...xs), x1 = Math.max(...xs), y0 = Math.min(...ys), y1 = Math.max(...ys)
  if (fixedY) { y0 = -fixedY; y1 = fixedY }
  if (x1 === x0) { x0--; x1++ }
  if (y1 === y0) { y0--; y1++ }
  if (vector) {
    // One unit must have the same length on both axes.
    const scale = Math.max((x1 - x0) / 268, (y1 - y0) / 144)
    x0 -= (268 * scale - x1 + x0) / 2
    y0 -= (144 * scale - y1 + y0) / 2
    x1 = x0 + scale * 268
    y1 = y0 + scale * 144
  }
  const x = (v: number) => 52 + (v - x0) / (x1 - x0) * 268
  const y = (v: number) => 158 - (v - y0) / (y1 - y0) * 144
  return <>
    <svg viewBox="0 0 344 188" role="img" aria-label={title}>
      {[0, .5, 1].map(t => <g key={t}>
        <path d={'M52 ' + (158 - t * 144) + 'h268'} stroke="currentColor" opacity=".15" />
        <text x="46" y={162 - t * 144} textAnchor="end">{fmt(y0 + t * (y1 - y0))}</text>
        <text x={52 + t * 268} y="180" textAnchor={t === 1 ? 'end' : t === 0 ? 'start' : 'middle'}>{fmt(x0 + t * (x1 - x0))}</text>
      </g>)}
      {y0 < 0 && y1 > 0 && <path d={'M52 ' + y(0) + 'h268'} stroke="currentColor" opacity=".3" />}
      {data.map(({ name, points }, i) => {
        const p = points[0]!, end = points[points.length - 1]!
        const angle = Math.atan2(y(end.y) - y(p.y), x(end.x) - x(p.x)) * 180 / Math.PI
        return <g key={i} style={{ color: ink(i) }}>
          <title>{name}</title>
          <polyline fill="none" stroke="currentColor" strokeWidth="2.3" strokeLinejoin="round"
            points={points.map(p => x(p.x) + ',' + y(p.y)).join(' ')} />
          {vector && (p.x !== end.x || p.y !== end.y)
            ? <path fill="currentColor" transform={'translate(' + x(end.x) + ' ' + y(end.y) + ') rotate(' + angle + ')'} d="M0 0 -10 5 -8 0 -10 -5Z" />
            : <circle cx={x(end.x)} cy={y(end.y)} r="3" fill="currentColor" />}
        </g>
      })}
    </svg>
    <div className={css.legend}>{data.map(({ name, points }, i) => <span key={i}>
      <i style={{ background: ink(i) }} />{name} {vector && xy(points[0]!) + ' → '}{xy(points.at(-1)!)}
    </span>)}</div>
    {!vector && <details><summary>查看数据</summary><div className={css.values}>{data.map(s => s.name + '  ' + s.points.map(xy).join('  ')).join('\n')}</div></details>}
  </>
}

const controls = { amplitude: ['振幅', 0, 10], frequency: ['频率', .1, 5], phase: ['相位', -Math.PI, Math.PI] } as const
type Control = keyof typeof controls

function sine(src: Fields, title: string, values: Partial<Record<Control, number>>, update: (key: Control, value: number) => void) {
  const a = values.amplitude ?? src.amplitude, f = values.frequency ?? src.frequency
  const phase = values.phase ?? src.phase ?? 0, offset = src.offset ?? 0, duration = src.duration
  if (!numeric(a) || a < 0 || a > 10 || !numeric(f) || f < .1 || f > 5 || !numeric(phase) || Math.abs(phase) > Math.PI ||
      !numeric(offset) || Math.abs(offset) > 10 || !numeric(duration) || duration < .1 || duration > 5) return null
  const points = Array.from({ length: 256 }, (_, i) => {
    const x = duration * i / 255
    const wave = Math.sin(2 * Math.PI * f * x + phase)
    return { x, y: offset + a * (Math.abs(wave) < 1e-13 ? 0 : wave) }
  })
  const allowed = Array.isArray(src.controls) ? src.controls : []
  const params = { amplitude: a, frequency: f, phase }
  return <>
    {plot([{ name: '正弦波', points }], title, false, Math.abs(offset) + Math.max(1, a, numeric(src.amplitude) ? src.amplitude : 1))}
    {(Object.keys(controls) as Control[]).filter(k => allowed.includes(k)).map(key => {
      const [name, min, max] = controls[key]
      return <label key={key}>{name}<input type="range" min={min} max={max} step={key === 'phase' ? .01 : .1}
        value={params[key]} aria-label={name} onChange={e => update(key, e.currentTarget.valueAsNumber)} />
        <output>{fmt(params[key])}</output></label>
    })}
  </>
}

export function InteractiveChart({ type, title, props, source }: { type: string; title: string; props: Fields; source: string }) {
  const [values, setValues] = useState<Partial<Record<Control, number>>>({})
  let graph: ReactNode = null
  const src = props.source
  if (type === 'diagram.flow') graph = flow(props)
  else if (type === 'chart.bar') graph = bars(props)
  else if (type === 'chart.line' && object(src) && src.kind === 'sine') {
    graph = sine(src, title, values, (key, value) => setValues(prev => ({ ...prev, [key]: value })))
  } else if (type === 'chart.line' && object(src) && src.kind === 'samples' && Array.isArray(src.series) && src.series.length <= 3) {
    const lines: Series[] = []
    for (const s of src.series) {
      if (object(s) && Array.isArray(s.points) && s.points.length && s.points.length <= 256 && s.points.every(point)) {
        lines.push({ name: label(s.name, '系列 ' + (lines.length + 1)), points: s.points })
      }
    }
    if (lines.length && lines.length === src.series.length && lines.reduce((n, s) => n + s.points.length, 0) <= 256) graph = plot(lines, title, false)
  } else if (type === 'diagram.vector' && Array.isArray(props.vectors) && props.vectors.length <= 16) {
    const arrows: Series[] = []
    for (const v of props.vectors) {
      if (object(v) && point(v.from) && point(v.to)) arrows.push({ name: label(v.label, label(v.id)), points: [v.from, v.to] })
    }
    if (arrows.length && arrows.length === props.vectors.length) graph = plot(arrows, title, true)
  }
  return <div className={css.chart}>
    {(label(props.x_label) || label(props.y_label)) && <span>{[label(props.x_label), label(props.y_label)].filter(Boolean).join(' / ')}</span>}
    {graph || <details open><summary>数据格式不完整，查看原文</summary><div className={css.values}>{source}</div></details>}
  </div>
}
