import request from "../utils/request";
import { inheritTransportRequestId } from "../utils/requestHelpers.mjs";
import { requireTicketResponse } from "../utils/ticketHelpers.mjs";

async function ticketRequest(config) {
  return requireTicketResponse(await request(config));
}

async function ticketAttachmentRequest(config) {
  const response = await request(config);
  const status = Number(response?.status);
  if (!Number.isFinite(status) || status < 200 || status >= 300) {
    if (!response?.message && !response?.data?.message) {
      const fallback = status === 403 ? "图片暂不可见或无权查看"
        : status === 404 ? "图片不存在或已被移除"
        : status === 410 ? "图片缓存已过期或已清理"
        : status >= 500 ? "服务器暂时无法读取该图片，请稍后重试"
        : "";
      if (fallback) {
        const enriched = { ...response, message: fallback };
        inheritTransportRequestId(enriched, response);
        return requireTicketResponse(enriched);
      }
    }
  }
  return requireTicketResponse(response);
}

export function getTickets(params = {}) {
  return ticketRequest({
    url: "/api/tickets",
    method: "get",
    params,
  });
}

export function createTicket(data) {
  return ticketRequest({
    url: "/api/tickets",
    method: "post",
    data,
  });
}

export function verifyTicketAppealAccount(data, signal) {
  return ticketRequest({
    url: "/api/tickets/appeal-verification",
    method: "post",
    data,
    signal,
    errorFeedback: "local",
  });
}

export function submitTicketAccountAction(id, data) {
  return ticketRequest({
    url: `/api/tickets/${encodeURIComponent(id)}/account-action`,
    method: "post",
    data,
    errorFeedback: "local",
  });
}

export function getTicket(id, params = {}) {
  return ticketRequest({
    url: `/api/tickets/${encodeURIComponent(id)}`,
    method: "get",
    params,
  });
}

export function addTicketMessage(id, data, params = {}) {
  return ticketRequest({
    url: `/api/tickets/${encodeURIComponent(id)}/messages`,
    method: "post",
    data,
    params,
  });
}

export function updateTicket(id, data) {
  return ticketRequest({
    url: `/api/tickets/${encodeURIComponent(id)}`,
    method: "put",
    data,
  });
}

export function testTicketNotification() {
  return ticketRequest({
    url: "/api/tickets/config/test",
    method: "post",
    timeout: 30_000,
  });
}

export function getTicketNotificationConfig() {
  return ticketRequest({
    url: "/api/tickets/config",
    method: "get",
  });
}

export function saveTicketNotificationConfig(data) {
  return ticketRequest({
    url: "/api/tickets/config",
    method: "put",
    data,
  });
}

export function retryTicketNotification(ticketId, notificationId) {
  return ticketRequest({
    url: `/api/tickets/${encodeURIComponent(
      ticketId
    )}/notifications/${encodeURIComponent(notificationId)}/retry`,
    method: "post",
  });
}

// ---- 工单图片附件 ----
//
// 时序：先上传（本地校验 + 加密落库 + pending），再异步检测。
// 上传成功立刻拿到附件 ID；建单/回复时把 ID 列表带上完成绑定。

export function uploadTicketAttachment(file, ticketId) {
  const form = new FormData();
  form.append("file", file);
  const query = ticketId
    ? `?ticketId=${encodeURIComponent(ticketId)}`
    : "";
  return ticketRequest({
    url: `/api/ticket-attachments${query}`,
    method: "post",
    data: form,
    timeout: 60_000,
  });
}

export function listTicketAttachments(ticketId) {
  return ticketRequest({
    url: `/api/tickets/${encodeURIComponent(ticketId)}/attachments`,
    method: "get",
    retryPolicy: "single",
  });
}

// 用户端读图：敏感图会返回 403 + code=TICKET_ATTACHMENT_HIDDEN（拿不到字节）。
// 调用方**只在 visible=true 时**才调用它。
export function getTicketAttachment(attachmentId) {
  return ticketAttachmentRequest({
    url: `/api/ticket-attachments/${encodeURIComponent(attachmentId)}`,
    method: "get",
    retryPolicy: "single",
    responseType: "blob",
    timeout: 20_000,
  });
}

// 管理端读图：可拉敏感图，服务端会写审计。
export function getTicketAttachmentAsAdmin(attachmentId) {
  return ticketAttachmentRequest({
    url: `/api/ticket-attachments/${encodeURIComponent(
      attachmentId
    )}/admin`,
    method: "get",
    retryPolicy: "single",
    responseType: "blob",
    timeout: 20_000,
  });
}
