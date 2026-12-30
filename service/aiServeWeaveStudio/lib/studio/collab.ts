import { ContractError } from "./contract.ts";
import type { GatewayFrame } from "./sse.ts";

/**
 * Collaboration rooms (协作房间) as Studio reads them from the Gateway's
 * /studio/v1/collab. The parsers throw ContractError on a shape they do not
 * know. A room's rules live in common/collab on the server; nothing here
 * decides what may happen.
 *
 * Studio 从 Gateway 的 /studio/v1/collab 读到的协作房间。解析器遇到无法识别的形状时抛出
 * ContractError。房间的规则在服务端的 common/collab；这里不决定什么可以发生。
 */

export type RoomStatus = "active" | "waiting" | "paused" | "done";
export type MemberStatus = "idle" | "queued" | "working" | "asking" | "stopped";
export type TaskStatus = "open" | "doing" | "blocked" | "done";

export interface Room {
  id: string;
  name: string;
  goal: string;
  status: RoomStatus;
  reason: string;
  tokenLimit: number;
  tokensUsed: number;
  reviewer: string;
  updatedAt: string;
}

export interface Member {
  name: string;
  role: string;
  model: string;
  status: MemberStatus;
  error: string;
  codeFile: string;
}

export interface Task {
  number: number;
  title: string;
  body: string;
  status: TaskStatus;
  block: string;
  assignee: string;
  asked: string;
  dependsOn: number[];
  createdBy: string;
  result: string;
  version: number;
}

export interface RoomState {
  room: Room;
  members: Member[];
  tasks: Task[];
}

export interface RoomFile {
  id: string;
  name: string;
  kind: string;
  size: number;
}

export interface RoomEvent {
  seq: number;
  kind: string;
  from: string;
  to: string;
  task: number;
  detail: string;
  text: string;
  turnId: string;
  file: RoomFile | null;
  at: string;
}

/** HUMAN is what the user is called in a room. / HUMAN 是用户在房间里的称呼。 */
export const HUMAN = "human";
export const MIN_MEMBERS = 2;
export const MAX_MEMBERS = 8;
export const MAX_ROOM_FILE_BYTES = 64 * 1024 * 1024;
export const DEFAULT_TOKEN_LIMIT = 5_000_000;
export const MAX_TOKEN_LIMIT = 1_000_000_000;
export const MAX_TEXT_BYTES = 16 * 1024;

function record(value: unknown): Record<string, unknown> {
  if (typeof value !== "object" || value === null || Array.isArray(value)) throw new ContractError();
  return value as Record<string, unknown>;
}

function required(source: Record<string, unknown>, key: string): string {
  const value = source[key];
  if (typeof value !== "string" || value === "") throw new ContractError();
  return value;
}

const optional = (source: Record<string, unknown>, key: string): string => (typeof source[key] === "string" ? (source[key] as string) : "");
const count = (source: Record<string, unknown>, key: string): number => (typeof source[key] === "number" ? (source[key] as number) : 0);

function list(value: unknown): unknown[] {
  if (value === null || value === undefined) return [];
  if (!Array.isArray(value)) throw new ContractError();
  return value;
}

export function parseRoom(value: unknown): Room {
  const source = record(value);
  return {
    id: required(source, "id"),
    name: required(source, "name"),
    goal: optional(source, "goal"),
    status: required(source, "status") as RoomStatus,
    reason: optional(source, "reason"),
    tokenLimit: count(source, "token_limit"),
    tokensUsed: count(source, "tokens_used"),
    reviewer: optional(source, "reviewer"),
    updatedAt: optional(source, "updated_at"),
  };
}

export function parseRooms(value: unknown): Room[] {
  return list(record(value).data).map(parseRoom);
}

export function parseRoomState(value: unknown): RoomState {
  const source = record(value);
  return {
    room: parseRoom(source.room),
    members: list(source.members).map((item) => {
      const m = record(item);
      return { name: required(m, "name"), role: optional(m, "role"), model: optional(m, "model"), status: required(m, "status") as MemberStatus, error: optional(m, "error"), codeFile: optional(m, "code_file") };
    }),
    tasks: list(source.tasks).map((item) => {
      const t = record(item);
      return {
        number: count(t, "number"), title: required(t, "title"), body: optional(t, "body"), status: required(t, "status") as TaskStatus, block: optional(t, "block"),
        assignee: optional(t, "assignee"), asked: optional(t, "asked"), dependsOn: list(t.depends_on).filter((n): n is number => typeof n === "number"),
        createdBy: optional(t, "created_by"), result: optional(t, "result"), version: count(t, "version"),
      };
    }),
  };
}

function parseEvent(value: unknown): RoomEvent {
  const e = record(value);
  let file: RoomFile | null = null;
  if (e.file !== undefined && e.file !== null) {
    const f = record(e.file);
    file = { id: required(f, "id"), name: required(f, "name"), kind: optional(f, "kind"), size: count(f, "size") };
  }
  return { seq: count(e, "seq"), kind: required(e, "kind"), from: optional(e, "from"), to: optional(e, "to"), task: count(e, "task"), detail: optional(e, "detail"), text: optional(e, "text"), turnId: optional(e, "turn_id"), file, at: optional(e, "at") };
}

export function parseEvents(value: unknown): RoomEvent[] {
  return list(record(value).events).map(parseEvent);
}

/** RoomView is what a room page shows. live is what the turns running on the
 * Gateway replica this page reached have written so far; a turn on another
 * replica shows only once it ends.
 * RoomView 是房间页面展示的内容。live 是在本页面所连 Gateway 副本上运行的回合目前写出的内容；
 * 其他副本上的回合只在结束后显示。 */
export interface RoomView {
  state: RoomState;
  events: RoomEvent[];
  live: Record<string, { member: string; text: string }>;
  deleted: boolean;
}

/** applyRoomFrame returns the view after one stream frame; a frame it cannot
 * read changes nothing.
 * applyRoomFrame 返回应用一个流帧之后的视图；读不懂的帧不产生变化。 */
export function applyRoomFrame(view: RoomView, frame: GatewayFrame): RoomView {
  try {
    switch (frame.event) {
      case "room":
        return { ...view, state: parseRoomState(frame.data) };
      case "events":
        return addEvents(view, parseEvents(frame.data));
      case "text": {
        const id = required(frame.data, "turn_id");
        const before = frame.data.offset === 0 ? "" : (view.live[id]?.text ?? "");
        return { ...view, live: { ...view.live, [id]: { member: required(frame.data, "member"), text: before + optional(frame.data, "text") } } };
      }
      case "deleted":
        return { ...view, deleted: true };
      default:
        return view;
    }
  } catch {
    return view;
  }
}

/** addEvents merges a page of events, newer or older, into the timeline. When
 * a newer page does not join on, what came before the gap is dropped: it can
 * be loaded again from there.
 * addEvents 把一页较新或较旧的事件并入时间线。较新的一页无法衔接时，丢弃缺口之前的内容：
 * 可以从那里重新加载。 */
export function addEvents(view: RoomView, page: RoomEvent[]): RoomView {
  if (page.length === 0) return view;
  const last = view.events.at(-1)?.seq ?? 0;
  const kept = view.events.length > 0 && page[0].seq > last + 1 ? [] : view.events;
  const merged = new Map(kept.map((e) => [e.seq, e]));
  const live = { ...view.live };
  for (const e of page) {
    merged.set(e.seq, e);
    if (e.kind === "turn") delete live[e.turnId];
  }
  return { ...view, events: [...merged.values()].sort((a, b) => a.seq - b.seq), live };
}

/** latestFiles lists the files of the timeline, newest first, with only the
 * newest code of each sender.
 * latestFiles 列出时间线中的文件，最新的在前；每个发送者的代码只保留最新一份。 */
export function latestFiles(events: RoomEvent[]): RoomEvent[] {
  const seen = new Set<string>();
  return events.toReversed().filter((e) => {
    if (!e.file) return false;
    if (e.file.kind !== "snapshot") return true;
    if (seen.has(e.from)) return false;
    seen.add(e.from);
    return true;
  });
}

/** fileHref is where a room's file is downloaded. / fileHref 是房间文件的下载地址。 */
export function fileHref(roomId: string, fileId: string, name: string): string {
  return `/api/studio/collab/rooms/${roomId}/files/${fileId}?name=${encodeURIComponent(name)}`;
}

/** fileLabel is what a file is called on screen: a snapshot's own name is a
 * digest.
 * fileLabel 是文件在界面上的名字：快照自己的名字是一段摘要。 */
export function fileLabel(event: RoomEvent): string {
  return event.file?.kind === "snapshot" ? `${memberLabel(event.from)}-code.bundle` : (event.file?.name ?? "");
}

export function fileSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / 1024 / 1024).toFixed(1)} MB`;
}

export function memberLabel(name: string): string {
  if (name === HUMAN) return "我";
  return name === "" ? "房间" : name;
}

/** validMemberName mirrors collab.ValidName. / validMemberName 与 collab.ValidName 一致。 */
export function validMemberName(name: string): boolean {
  return /^[\p{L}\p{N}][\p{L}\p{N}_-]*$/u.test(name) && [...name].length <= 32 && !["human", "all", "inbox"].includes(name.toLowerCase());
}

export const ROOM_STATUS_TEXT: Record<RoomStatus, string> = { active: "进行中", waiting: "等你处理", paused: "已暂停", done: "已完成" };
export const MEMBER_STATUS_TEXT: Record<MemberStatus, string> = { idle: "空闲", queued: "排队中", working: "工作中", asking: "等你回答", stopped: "已停下" };
export const TASK_STATUS_TEXT: Record<TaskStatus, string> = { open: "待开始", doing: "进行中", blocked: "受阻", done: "已完成" };

/** roomReasonText says why a room stopped and what to do about it.
 * roomReasonText 说明房间为何停下，以及该怎么做。 */
export function roomReasonText(room: Room): string {
  switch (room.reason) {
    case "question":
      return "有成员在等你回答问题。回复后继续。";
    case "blocked":
      return "有任务或成员受阻。重试成员，或把任务改派给别人。";
    case "idle":
      return "没有安排任何任务。发一条消息或新增任务来继续。";
    case "user":
      return room.status === "paused" ? "你暂停了房间。" : "";
    case "turn_limit":
      return "成员已连续工作 60 个回合而你没有发言。确认方向后继续。";
    case "token_limit":
      return "用量已达到房间上限。提高上限后继续。";
    case "insufficient_balance":
      return "余额不足，充值后继续。";
    case "access_revoked":
      return "账号当前无权继续，请联系管理员。";
    default:
      return "";
  }
}

/** turnErrorText is the fixed wording for why a member stopped or a task is
 * blocked.
 * turnErrorText 是成员停下或任务受阻原因的固定文案。 */
export function turnErrorText(code: string): string {
  switch (code) {
    case "":
      return "";
    case "canceled":
      return "已被你停止";
    case "interrupted":
      return "执行中断，结果未知，需要你决定是否重试";
    case "node_lost":
      return "执行节点断开，结果未知，需要你决定是否重试";
    case "node_unavailable":
      return "工作区所在的节点暂时连不上";
    case "no_capable_node":
      return "暂无可用的执行节点";
    case "model_not_allowed":
      return "没有使用该模型的权限";
    case "turn_timeout":
      return "单个回合超过 30 分钟";
    case "workspace_full":
      return "工作区超出大小限制";
    case "rate_limited":
    case "backpressure":
      return "暂时繁忙，稍后自动开始";
    case "storage_unavailable":
      return "文件存储暂不可用";
    case "declined_by_all":
      return "所有成员都没有认领";
    case "no_progress":
      return "成员提醒后仍无进展";
    default:
      return "执行失败";
  }
}

const TASK_EVENT_TEXT: Record<string, string> = { added: "新增了任务", doing: "认领了任务", handoff: "交接了任务", done: "完成了任务", dropped: "放弃了任务", blocked: "任务受阻", reopened: "重新安排了任务" };
const ACTION_TEXT: Record<string, string> = { send: "发送消息", add_task: "新增任务", take: "认领任务", handoff: "交接任务", done: "完成任务", drop: "放弃任务", attach: "附带文件", ask_human: "提问" };

/** eventText is the one-line account of an event other than something said.
 * eventText 是除发言之外的事件的一行说明。 */
export function eventText(event: RoomEvent): string {
  const who = memberLabel(event.from);
  switch (event.kind) {
    case "task": {
      const to = event.to !== "" && event.to !== event.from ? `，交给${memberLabel(event.to)}` : "";
      const what = `${TASK_EVENT_TEXT[event.detail] ?? "更新了任务"} #${event.task}${event.detail === "blocked" ? `：${turnErrorText(event.text)}` : to}`;
      return event.from === "" ? what : `${who} ${what}`;
    }
    case "file":
      return event.file?.kind === "snapshot" ? `${who} 提交了代码` : `${who} 发来文件${event.to === "" ? "" : `，给${memberLabel(event.to)}`}`;
    case "turn":
      return event.detail === "succeeded" ? `${who} 完成了一个回合` : `${who} 停下了：${turnErrorText(event.text)}`;
    case "rejected":
      return `${who} 的一个操作没有生效：${ACTION_TEXT[event.detail] ?? "未知操作"}`;
    case "room":
      if (event.detail === "created") return "房间已创建";
      if (event.detail === "resumed") return "房间已继续";
      return `房间${ROOM_STATUS_TEXT[event.detail as RoomStatus] ?? "已更新"}`;
    default:
      return "";
  }
}

export interface DraftMember {
  name: string;
  role: string;
  model: string;
}

/** ROLE_TEMPLATES are starting points: each can be edited before the room is
 * made, and none carries any authority over another.
 * ROLE_TEMPLATES 只是起点：建房前都可以修改，彼此之间没有任何权限差别。 */
export const ROLE_TEMPLATES: { name: string; role: string }[] = [
  {
    name: "开发",
    role: "负责实现功能和修复缺陷。先把目标拆成小任务写到任务板，再逐个完成。改完代码后提交，并在交接时说明改了什么、怎样验证。收到问题后修复再交回，不要自己宣布测试通过。",
  },
  {
    name: "测试",
    role: "负责验证。收到交接后合并对方的代码，运行现有测试，并为改动补充必要的测试。发现问题时写清复现步骤、期望和实际结果，把任务交还给开发；确认通过后完成任务。不要替开发修改功能代码。",
  },
  {
    name: "评审",
    role: "负责检查代码与目标是否一致。关注正确性、边界情况、安全和可读性。只提出确实需要改的问题，说明位置和理由；没有问题就明确说可以通过。不确定的产品取舍向用户提问。",
  },
];

/** draftProblem says what stops a draft room from being made, or "".
 * draftProblem 说明草稿房间为何还不能创建，没有问题时为 ""。 */
export function draftProblem(draft: { name: string; goal: string; members: DraftMember[]; tokenLimit: number }): string {
  const bytes = (text: string) => new TextEncoder().encode(text).length;
  if (draft.name.trim() === "") return "请填写房间名称。";
  if (draft.goal.trim() === "") return "请填写目标。";
  if (bytes(draft.goal) > MAX_TEXT_BYTES) return "目标太长，请缩短到约 5000 字以内。";
  if (draft.members.length < MIN_MEMBERS) return `至少需要 ${MIN_MEMBERS} 名成员。`;
  const seen = new Set<string>();
  for (const member of draft.members) {
    const name = member.name.trim();
    if (!validMemberName(name)) return "成员名只能用文字、数字、- 和 _，最长 32 个字，且不能是 human、all 或 inbox。";
    if (seen.has(name.toLowerCase())) return `成员名「${name}」重复了。`;
    seen.add(name.toLowerCase());
    if (member.model === "") return `请为「${name}」选择模型。`;
    if (bytes(member.role) > MAX_TEXT_BYTES) return `「${name}」的角色说明太长。`;
  }
  if (!Number.isInteger(draft.tokenLimit) || draft.tokenLimit < 1 || draft.tokenLimit > MAX_TOKEN_LIMIT) return "用量上限无效。";
  return "";
}

/** collabErrorText words the codes only rooms use, and leaves the rest to
 * fallback.
 * collabErrorText 给出仅房间使用的错误码文案，其余交给 fallback。 */
export function collabErrorText(code: string, fallback: (code: string) => string): string {
  switch (code) {
    case "not_found":
      return "房间、成员或任务不存在，可能已被删除。";
    case "limit_reached":
      return "房间数量已达上限，请删除旧房间后重试。";
    case "task_changed":
      return "任务刚刚被更新，请查看最新状态后重试。";
    case "room_state":
      return "房间当前状态不允许这个操作，请查看最新状态。";
    case "model_unavailable":
      return "有成员的模型当前不能参与协作，请换一个模型。";
    case "content_policy_violation":
      return "内容不符合平台的内容规则，请修改后重试。";
    case "attachment_too_large":
    case "too_large":
      return "单个文件不能超过 64 MB。";
    case "artifact_storage_unavailable":
      return "当前部署没有配置文件存储，暂时不能传文件。";
    case "storage_unavailable":
      return "房间暂时无法读写，请稍后重试。";
    case "too_many_streams":
      return "打开的房间页面太多，请关闭一些。";
    default:
      return fallback(code);
  }
}
