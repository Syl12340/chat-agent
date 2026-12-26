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
  // A range input only reaches min + k*step for an integer k with
  // k <= floor((max-min)/step). Clamping the value after snapping can land off that
  // grid: max 10 with step 6 used to snap 10 back to 10 while the handle sat on 6,
  // and the label and the result kept saying 10. Clamp the index first.
  const span = Math.max(0, slider.max - slider.min)
  const steps = Math.max(0, Math.floor(span / step + 1e-9))
  const index = Math.min(steps, Math.max(0, Math.round((value - slider.min) / step)))
  // Binary floats put 3 * 0.1 at 0.30000000000000004; keep twelve significant digits
  // so the handle, the label and the arithmetic read the same number (this also
  // handles tiny steps written in scientific notation).
  return Number((slider.min + index * step).toPrecision(12))
}

// The payload sent for an "apply_params" card action. Values are re-snapped to
// the grid the range inputs can actually reach, so the number the model sees is
// exactly the number the handle and the label showed.
export function calculatorActionPayload(
  node: { formula?: string; sliders?: CalculatorSlider[] },
  values: number[],
): { formula: string; values: number[]; labels: string[] } {
  const sliders = node.sliders || []
  return {
    formula: node.formula || 'linear_budget',
    values: sliders.map((slider, index) => snapToStep(slider, values[index] ?? slider.default)),
    labels: sliders.map(slider => slider.label),
  }
}
