/** formatCredits shows credits with as many digits as they need.
 * formatCredits 按所需位数显示美元。 */
export function formatCredits(credits: number): string {
  if (credits === 0) return "0";
  const digits = credits >= 100 ? 0 : credits >= 1 ? 2 : 4;
  return String(Number(credits.toFixed(digits)));
}
