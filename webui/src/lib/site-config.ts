const rawSiteName = process.env.NEXT_PUBLIC_SITE_NAME?.trim();
const rawSiteTitle = process.env.NEXT_PUBLIC_SITE_TITLE?.trim();
const rawSiteDescription = process.env.NEXT_PUBLIC_SITE_DESCRIPTION?.trim();
const rawSiteIcon = process.env.NEXT_PUBLIC_SITE_ICON?.trim();

export const SITE_NAME = rawSiteName || "Twilight";
export const SITE_TITLE = rawSiteTitle || `${SITE_NAME} - Emby 管理系统`;
export const SITE_DESCRIPTION = rawSiteDescription || `${SITE_NAME} 的 Emby/Jellyfin 管理系统`;
export const SITE_ICON = rawSiteIcon || "/favicon.png";

/** 浏览器标签标题后缀，与 `SITE_TITLE` 的默认组成保持一致。 */
const SITE_TITLE_SUFFIX = "- Emby 管理系统";

/**
 * 用运行时站点名（`system/info` 的 `name`，即后台 `Global.server_name`）拼出
 * 浏览器标签标题。
 *
 * `generateMetadata` 在 `app/layout.tsx` 里只能读到构建期/请求期的环境变量，
 * 所以管理员在配置页改服务器名之后标签标题一直不变。system store 是运行时名
 * 的唯一来源，这里只负责把它翻译成标题；没有拿到运行时名称时退回静态常量，
 * 保证 SSR 首屏不会出现空标题。
 */
export function siteTitleForRuntimeName(name?: string | null): string {
  const trimmed = name?.trim();
  return trimmed ? `${trimmed} ${SITE_TITLE_SUFFIX}` : SITE_TITLE;
}
