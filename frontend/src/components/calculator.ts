// The calculator card's arithmetic and its slider grid live here rather than in the
// component so both can be checked without rendering.

export interface CalculatorSlider {
  label: string
  unit?: string
  min: number
  max: number
  step: number
  default: number
}

export function calculate(formula: string | undefined, values: number[]): number {
  const [a = 0, b = 0, c = 0] = values
  if (formula === 'compound_growth') return a * Math.pow(1 + b / 100, c)
  if (formula === 'quota_matrix') return a * b - c
  return a * b
}

// A range input quantises its own value to the min/step grid, so a default that is
// off the grid leaves the handle resting on one number while the label and the
// result keep using another. Snapping where the value enters state is what keeps the
// handle, the label and the arithmetic reading the same number.
export function snapToStep(slider: CalculatorSlider, value: number): number {
  const step = slider.step > 0 ? slider.step : 1
  const grid = Math.round((value - slider.min) / step)
  const snapped = Math.min(slider.max, Math.max(slider.min, slider.min + grid * step))
  // Binary floats put 3 * 0.1 at 0.30000000000000004; round to the step's own
  // precision so what is shown is what was chosen.
  const digits = (String(step).split('.')[1] || '').length
  return digits > 0 && digits <= 6 ? Number(snapped.toFixed(digits)) : snapped
}
