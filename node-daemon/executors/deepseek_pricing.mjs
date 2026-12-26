// What a DeepSeek run costs, so that task budgets apply to it.
//
// USD per 1M tokens at the peak rate, ignoring cache discounts: a spend ceiling
// should count too much rather than too little. These figures come from
// third-party listings (December 2026), not from DeepSeek's own page; set
// DEEPSEEK_PRICE_INPUT_PER_1M and DEEPSEEK_PRICE_OUTPUT_PER_1M on the node to
// use your contract prices.
const PRICES = {
  'deepseek-flash': { input: 0.30, output: 1.20 },
  'deepseek-v4-pro': { input: 1.32, output: 3.96 },
};
// A model we have no price for costs as much as the dearest one.
const DEAREST = PRICES['deepseek-v4-pro'];

function override(value, fallback) {
  const n = Number(value);
  return value !== undefined && value !== '' && Number.isFinite(n) && n >= 0 ? n : fallback;
}

export function deepseekCostUSD(model, usage, env = process.env) {
  const price = PRICES[model] ?? DEAREST;
  const input = override(env.DEEPSEEK_PRICE_INPUT_PER_1M, price.input);
  const output = override(env.DEEPSEEK_PRICE_OUTPUT_PER_1M, price.output);
  const cost = ((usage?.prompt_tokens ?? 0) * input + (usage?.completion_tokens ?? 0) * output) / 1e6;
  return Number(cost.toFixed(6));
}

// About four characters to a token, for a stream that ended without usage.
export function estimateUsage(promptText, outputText) {
  return { prompt_tokens: Math.ceil(promptText.length / 4), completion_tokens: Math.ceil(outputText.length / 4) };
}
