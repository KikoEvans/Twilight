/**
 * 批量“添加天数”的纯函数归一化与准入判定。
 *
 * 单独成文件的原因：这段逻辑需要能被 `node --test` 直接执行（webui/scripts/
 * test-batch-add-days.cjs 用 typescript.transpileModule 加载），因此不能依赖
 * "@/..." 别名或任何 React/浏览器 API。
 *
 * 后端契约（internal/api/batch_operations_service.go 的 batchOperationResult）：
 *   { success: []int64; failed: []{uid, code, message}; selected_all?; metadata? }
 * `success` / `failed` 是数组而不是计数，失败原因字段叫 `message`。
 */

/** 与后端 requireBatchPayload(maxUsers) 对齐的批量上限。 */
export const BATCH_ADD_DAYS_MAX_USERS = 200;

export interface BatchAddDaysFailureLike {
  uid: number;
  code?: string;
  message: string;
}

export interface BatchAddDaysResponseLike {
  success?: number[] | null;
  failed?: BatchAddDaysFailureLike[] | null;
  selected_all?: boolean;
  metadata?: Record<string, unknown> | null;
}

export interface BatchAddDaysSummary {
  /** 成功 UID 列表（原样保留，供需要逐条展示的调用方使用）。 */
  successUids: number[];
  successCount: number;
  failedCount: number;
  /** 归一化后的失败明细：uid / code / message 都保证存在（message 可能为空串）。 */
  failures: BatchAddDaysFailureLike[];
  /** toast variant：有任何失败就是 default（中性提示），全部成功才是 success。 */
  variant: "success" | "default";
  selectedAll: boolean;
}

/**
 * 把批量添加天数的响应收敛成 UI 需要的摘要。
 *
 * 对畸形响应做防御：非数组 / 非数字的条目会被丢弃，而不是让页面崩在 `.map` 上。
 */
export function summarizeBatchAddDays(
  response?: BatchAddDaysResponseLike | null,
): BatchAddDaysSummary {
  const rawSuccess = response?.success;
  const successUids = Array.isArray(rawSuccess)
    ? rawSuccess.filter((uid): uid is number => typeof uid === "number" && Number.isFinite(uid))
    : [];

  const rawFailed = response?.failed;
  const failures = Array.isArray(rawFailed)
    ? rawFailed
        .filter((item): item is BatchAddDaysFailureLike => Boolean(item) && typeof item.uid === "number")
        .map((item) => ({
          uid: item.uid,
          code: item.code,
          message: typeof item.message === "string" ? item.message : "",
        }))
    : [];

  return {
    successUids,
    successCount: successUids.length,
    failedCount: failures.length,
    failures,
    variant: failures.length > 0 ? "default" : "success",
    selectedAll: Boolean(response?.selected_all),
  };
}

export type BatchSelectionScope = "manual" | "emby" | "all";

export type BatchAddDaysScopeError = "" | "virtual_scope" | "too_many";

/**
 * 批量添加天数的前端准入判定。
 *
 * 后端 `handleV2BatchAddDaysUsers` 走 `requireBatchPayload`，只接受显式 `uids`
 * （非空且 ≤200），不会解析 `select_all` / `filter`。因此：
 *   - 虚拟范围（全选 / Emby 匹配）必须在前端拦下，否则请求必然 400；
 *   - 显式勾选也要校验 200 上限，避免把必然失败的请求发出去。
 */
export function batchAddDaysScopeError(
  scope: BatchSelectionScope,
  selectedCount: number,
): BatchAddDaysScopeError {
  if (scope !== "manual") return "virtual_scope";
  if (selectedCount > BATCH_ADD_DAYS_MAX_USERS) return "too_many";
  return "";
}
