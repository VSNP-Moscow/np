export const TOOKEN_MODEL = process.env.TOOKEN_MODEL || "qwen3.8-flash";
export const TOOKEN_SEARCH_MODEL = process.env.TOOKEN_SEARCH_MODEL || "gpt-5.6-luna";

export function publicSourceUrl(value) {
  try {
    const url = new URL(value);
    if (!["http:", "https:"].includes(url.protocol) || url.username || url.password) return "";
    url.hash = "";
    for (const param of [...url.searchParams.keys()]) {
      if (param.startsWith("utm_") || param === "ysclid") url.searchParams.delete(param);
    }
    return url.href;
  } catch { return ""; }
}

async function request(endpoint, body, timeout) {
  const response = await fetch(`https://tooken.club/v1/${endpoint}`, {
    method: "POST",
    headers: { Authorization: `Bearer ${process.env.TOOKEN_API_KEY}`, "Content-Type": "application/json" },
    signal: AbortSignal.timeout(timeout),
    redirect: "error",
    body: JSON.stringify(body),
  });
  const payload = await response.json().catch(() => ({}));
  if (!response.ok) throw Object.assign(new Error(`Tooken API HTTP ${response.status}`), { status: response.status });
  return payload;
}

export async function callTooken(messages, { googleSearch, maxTokens, searchTimeout = 35000 }) {
  if (googleSearch) {
    const system = messages.find(message => message.role === "system")?.content || "";
    const input = messages.filter(message => message.role !== "system");
    const payload = await request("responses", {
      model: TOOKEN_SEARCH_MODEL,
      instructions: `${system}\nИспользуй встроенный веб-поиск. В поисковые запросы не включай имена, контакты и частные сведения. Ссылайся только на найденные страницы; не выдумывай ссылки. Если ответ содержит JSON, ставь ссылки-цитаты отдельно от JSON, чтобы его можно было разобрать.`,
      input: input.length === 1 && input[0].role === "user" ? input[0].content : input,
      tools: [{ type: "web_search", search_context_size: "low" }],
      tool_choice: "required",
      max_output_tokens: maxTokens + 600,
      reasoning: { effort: "low" },
      store: false,
    }, searchTimeout);
    const output = payload.output || [];
    const searchCalls = output.filter(item => item.type === "web_search_call" && item.status === "completed");
    if (!searchCalls.length) throw Object.assign(new Error("No completed web search"), { code: "NoSearchResults" });
    const answer = output.filter(item => item.type === "message").flatMap(item => item.content || []).filter(item => item.type === "output_text");
    const text = answer.map(item => item.text).join("\n");
    if (!text.trim()) throw new Error("Tooken search returned an empty answer");
    const urls = [
      ...searchCalls.flatMap(({ action }) => [action?.url, ...(action?.sources || []).map(source => source.url)]),
      ...answer.flatMap(item => (item.annotations || []).filter(annotation => annotation.type === "url_citation").map(annotation => annotation.url)),
    ];
    return { text, sources: [...new Set(urls.map(publicSourceUrl).filter(Boolean))], raw: payload };
  }
  const payload = await request("chat/completions", {
    model: TOOKEN_MODEL, messages, max_tokens: maxTokens, temperature: 0.35,
    ...(TOOKEN_MODEL === "qwen3.8-flash" ? { chat_template_kwargs: { enable_thinking: false } } : {}),
  }, 20000);
  const text = payload.choices?.[0]?.message?.content;
  if (typeof text !== "string" || !text.trim()) throw new Error("Tooken returned an empty answer");
  return { text, sources: [], raw: payload };
}
