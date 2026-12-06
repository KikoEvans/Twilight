"use client";

import { useEffect } from "react";
import { usePathname } from "next/navigation";

import { useSystemStore } from "@/store/system";
import { siteTitleForRuntimeName } from "@/lib/site-config";

/**
 * 把运行时站点名（`system/info` 的 `name` ← 后台 `Global.server_name`）同步到
 * 浏览器标签标题。
 *
 * 为什么需要这个组件：`app/layout.tsx` 的 `generateMetadata` 是服务端阶段执行
 * 的，只能看到构建期/请求期的环境变量，管理员改完服务器名后标签标题不会变。
 * 运行时名称的唯一来源是 system store，登录态布局、认证页布局和配置页都会
 * 拉取它，所以这里订阅 store 即可。
 *
 * 依赖 `pathname` 是因为 App Router 在客户端跳转时会用新的 metadata 覆盖
 * `document.title`；把路径带上可以在每次跳转后重新写回运行时标题。
 */
export function TitleSync() {
  const siteName = useSystemStore((state) => state.info?.name);
  const pathname = usePathname();

  useEffect(() => {
    if (typeof document === "undefined") return;
    document.title = siteTitleForRuntimeName(siteName);
  }, [siteName, pathname]);

  return null;
}
