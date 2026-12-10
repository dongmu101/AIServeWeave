import type { StudioModel } from "./contract.ts";

/**
 * Searching the model picker. A query matches a model when every word of it
 * appears, ignoring case, in the model's name or id, so "opus 5" finds
 * "claude-opus-5-5". An empty query keeps the whole list in catalog order.
 *
 * 模型选择器的搜索。查询中的每个词都（不区分大小写地）出现在模型名称或 id 里即为匹配，
 * 因此「opus 5」能找到「claude-opus-5-5」。查询为空时保留整个列表，按目录顺序。
 */

/** MODEL_SEARCH_THRESHOLD is how many models it takes for the picker to show
 * its search box; a short list is quicker to scan than to type into.
 * MODEL_SEARCH_THRESHOLD 是选择器显示搜索框所需的模型数；列表很短时扫一眼比输入更快。 */
export const MODEL_SEARCH_THRESHOLD = 7;

/** filterModels returns the models matching query, in their original order.
 * filterModels 返回与 query 匹配的模型，保持原有顺序。 */
export function filterModels(models: StudioModel[], query: string): StudioModel[] {
  const words = query.toLowerCase().split(/\s+/).filter(Boolean);
  if (words.length === 0) return models;
  return models.filter((model) => {
    const haystack = `${model.name}\n${model.id}`.toLowerCase();
    return words.every((word) => haystack.includes(word));
  });
}
