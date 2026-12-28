import { Check, Plus, Save, Trash2 } from 'lucide-react';
import React, { useCallback, useEffect, useRef, useState } from 'react';
import { deleteMessageFilter, getMessageFilters, saveMessageFilter } from '../api';
import type { MessageFilter } from '../api';

/** MessageFilterPanelProps 描述过滤词设置面板的账号边界。 */
interface MessageFilterPanelProps {
  /** accountID 是当前选中账号；空值只展示选择账号提示。 */
  accountID: string;
}

/** emptyFilter 生成绑定 accountID 的空过滤词草稿。 */
const emptyFilter = (accountID: string): MessageFilter => ({ id: 0, cookie_id: accountID, keyword: '', action: 'skip_reply', enabled: true });

/** MessageFilterPanel 编辑两类独立动作的账号过滤词。 */
const MessageFilterPanel: React.FC<MessageFilterPanelProps> = ({ accountID }) => {
  // filters 是服务端回读的当前账号过滤规则。
  const [filters, setFilters] = useState<MessageFilter[]>([]);
  // draft 是当前单条编辑草稿；null 表示没有待保存编辑。
  const [draft, setDraft] = useState<MessageFilter | null>(null);
  // busy、setBusy 控制规则写入期间的禁用状态。
  const [busy, setBusy] = useState(false);
  // error、setError 展示当前读取或写入失败原因。
  const [error, setError] = useState('');
  // notice、setNotice 告知用户最近一次成功保存或删除。
  const [notice, setNotice] = useState('');
  // writeAbort 记录当前账号过滤规则写入与保存后的权威回读。
  const writeAbort = useRef<AbortController | null>(null);

  // reload 在账号切换或卸载时中止旧请求，并丢弃迟到结果。
  const reload = useCallback(/* signal 是账号切换时取消该列表读取的请求令牌。 */ async (signal: AbortSignal): Promise<void> => {
    if (!accountID) {
      setFilters([]);
      setDraft(null);
      return;
    }
    // rows 是仅属于当前账号的服务端过滤规则。
    const rows = await getMessageFilters(accountID, { signal });
    if (!signal.aborted) setFilters(rows);
  }, [accountID]);

  useEffect(/* 当前副作用同步当前账号过滤规则并取消过期读取。 */ () => {
    // controller 使账号切换或卸载能够取消本轮列表请求。
    const controller = new AbortController();
    setError('');
    void reload(controller.signal).catch(/* error 保存本次账号规则读取失败原因。 */ error => {
      if (!controller.signal.aborted) setError(error instanceof Error ? error.message : '读取过滤词失败');
    });
    return /* 当前清理函数取消切换账号前的过滤规则读取。 */ () => controller.abort();
  }, [reload]);

  useEffect(/* 当前清理函数在账号切换或卸载时取消旧账号保存与后续回读。 */ () => /* 当前 effect 返回账号写入清理函数。 */ () => {
    writeAbort.current?.abort();
    writeAbort.current = null;
  }, [accountID]);

  // saveDraft 保存并回读一条规则，服务端响应替换对应 UI 草稿。
  const saveDraft = async (): Promise<void> => {
    if (!draft || !accountID) return;
    setBusy(true);
    setError('');
    setNotice('');
    writeAbort.current?.abort();
    // controller 将保存和随后权威回读绑定在同一请求生命周期。
    const controller = new AbortController();
    writeAbort.current = controller;
    try {
      // saved 是服务器确认后返回的单条过滤规则模型。
      const saved = await saveMessageFilter({ ...draft, cookie_id: accountID }, { signal: controller.signal });
      if (controller.signal.aborted) return;
      // rows 是保存后再次读取的当前账号权威规则集合。
      const rows = await getMessageFilters(accountID, { signal: controller.signal });
      if (controller.signal.aborted) return;
      setFilters(current => /* current 保存回读前列表；只用权威响应替换对应 ID。 */ {
        // confirmedRows 兼容列表回读短暂空结果，同时至少保留本次服务端确认的规则。
        const confirmedRows = rows.length > 0 ? rows : current;
        return saved.id > 0 && !confirmedRows.some(/* rule 是当前权威列表中的过滤规则。 */ rule => rule.id === saved.id)
          ? [...confirmedRows, saved]
          : confirmedRows.map(/* rule 是需要按稳定主键替换或原样保留的过滤规则。 */ rule => rule.id === saved.id ? saved : rule);
      });
      setDraft(current => /* current 是保存期间可能被用户更新的草稿；仅同步同一规则 ID。 */ current && current.id === draft.id ? saved : current);
      setNotice('过滤词已保存并回读');
    } catch (/* saveError 保存当前保存或回读失败原因。 */ saveError) {
      if (!controller.signal.aborted) setError(saveError instanceof Error ? saveError.message : '保存失败');
    } finally {
      if (writeAbort.current === controller) {
        writeAbort.current = null;
        setBusy(false);
      }
    }
  };

  // removeFilter 删除用户明确选择的一条规则并回读剩余配置。
  const removeFilter = async (id: number): Promise<void> => {
    if (!window.confirm('删除这条过滤规则？')) return;
    setBusy(true);
    setError('');
    writeAbort.current?.abort();
    // controller 在账号切换时取消删除请求反馈。
    const controller = new AbortController();
    writeAbort.current = controller;
    try {
      await deleteMessageFilter(id, { signal: controller.signal });
      if (controller.signal.aborted) return;
      setFilters(current => /* current 是删除前的服务端列表。 */ current.filter(/* rule 是待保留的其他过滤项。 */ rule => rule.id !== id));
      setDraft(current => /* current 若正编辑被删除项则一并清空。 */ current?.id === id ? null : current);
      setNotice('过滤词已删除');
    } catch (/* deleteError 保存当前删除请求的失败原因。 */ deleteError) {
      if (!controller.signal.aborted) setError(deleteError instanceof Error ? deleteError.message : '删除失败');
    } finally {
      if (writeAbort.current === controller) {
        writeAbort.current = null;
        setBusy(false);
      }
    }
  };

  if (!accountID) return <div className="py-16 text-center text-gray-500">先选择一个账号</div>;

  // replyRules、notificationRules 分离互斥动作，避免把通知抑制误作回复拦截。
  const replyRules = filters.filter(/* rule 是仅跳过自动回复的当前账号规则。 */ rule => rule.action === 'skip_reply');
  // notificationRules 只影响浏览器新消息提示。
  const notificationRules = filters.filter(/* rule 是仅跳过浏览器通知的当前账号规则。 */ rule => rule.action === 'skip_notify');
  // visibleRules 用于判断两栏均为空且没有编辑草稿的空状态。
  const visibleRules = [...replyRules, ...notificationRules];

  return (
    <section className="space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-3 border-b border-gray-200 pb-4">
        <div>
          <h2 className="text-lg font-bold text-gray-900">消息过滤</h2>
          <p className="mt-1 text-sm text-gray-600">忽略大小写的包含匹配；聊天记录、系统卡片与未读数保持不变。</p>
        </div>
        <button type="button" onClick={/* 用户明确新增当前账号的空过滤规则草稿。 */ () => setDraft(emptyFilter(accountID))} className="inline-flex items-center gap-2 rounded-md border border-gray-300 px-3 py-2 text-sm text-gray-700 hover:bg-gray-50">
          <Plus className="h-4 w-4" /> 新增过滤词
        </button>
      </div>

      {error && <p role="alert" className="text-sm text-red-700">{error}</p>}
      {notice && <p role="status" className="text-sm text-green-700">{notice}</p>}

      <div className="grid gap-6 lg:grid-cols-2">
        <section className="space-y-3" aria-labelledby="skip-reply-heading">
          <h3 id="skip-reply-heading" className="font-semibold text-gray-900">跳过自动回复 <span className="ml-1 text-sm font-normal text-gray-500">{replyRules.length}</span></h3>
          {replyRules.map(/* rule 是当前跳过自动回复规则表的一行。 */ rule => <FilterRow key={rule.id} rule={rule} selected={draft?.id === rule.id} busy={busy} onEdit={setDraft} onDelete={removeFilter} />)}
          {replyRules.length === 0 && <p className="border-t border-gray-200 py-3 text-sm text-gray-500">暂无规则</p>}
        </section>
        <section className="space-y-3" aria-labelledby="skip-notify-heading">
          <h3 id="skip-notify-heading" className="font-semibold text-gray-900">跳过浏览器通知 <span className="ml-1 text-sm font-normal text-gray-500">{notificationRules.length}</span></h3>
          {notificationRules.map(/* rule 是当前跳过浏览器通知规则表的一行。 */ rule => <FilterRow key={rule.id} rule={rule} selected={draft?.id === rule.id} busy={busy} onEdit={setDraft} onDelete={removeFilter} />)}
          {notificationRules.length === 0 && <p className="border-t border-gray-200 py-3 text-sm text-gray-500">暂无规则</p>}
        </section>
      </div>

      {draft && <div className="max-w-2xl space-y-4 border-t border-gray-200 pt-5">
        <div className="grid gap-4 sm:grid-cols-[minmax(0,1fr)_220px]">
          <label className="block text-sm font-medium text-gray-700">包含词
            <input maxLength={200} value={draft.keyword} onChange={/* 当前回调更新过滤词文本草稿。 */ event => setDraft({ ...draft, keyword: event.target.value })} className="mt-2 w-full rounded-md border border-gray-300 px-3 py-2" />
          </label>
          <label className="block text-sm font-medium text-gray-700">用途
            <select value={draft.action} onChange={/* 当前回调选择唯一过滤用途，二类动作不能同时触发。 */ event => setDraft({ ...draft, action: event.target.value as MessageFilter['action'] })} className="mt-2 w-full rounded-md border border-gray-300 bg-white px-3 py-2">
              <option value="skip_reply">跳过自动回复</option>
              <option value="skip_notify">跳过浏览器通知</option>
            </select>
          </label>
        </div>
        <label className="flex items-center gap-2 text-sm text-gray-800">
          <input type="checkbox" checked={draft.enabled} onChange={/* 当前回调切换过滤词启停草稿。 */ event => setDraft({ ...draft, enabled: event.target.checked })} /> 启用
        </label>
        <div className="flex gap-2">
          <button type="button" onClick={/* 用户明确保存当前单用途过滤词草稿。 */ () => void saveDraft()} disabled={busy || !draft.keyword.trim()} className="inline-flex items-center gap-2 rounded-md bg-emerald-700 px-4 py-2 text-sm font-semibold text-white disabled:opacity-50"><Save className="h-4 w-4" /> 保存</button>
          <button type="button" onClick={/* 用户放弃当前尚未提交的规则草稿。 */ () => setDraft(null)} className="rounded-md border border-gray-300 px-4 py-2 text-sm text-gray-700">取消</button>
        </div>
      </div>}
      {visibleRules.length === 0 && !draft && <p className="sr-only">暂无消息过滤规则</p>}
    </section>
  );
};

/** FilterRowProps 描述一个过滤规则列表行的编辑动作。 */
interface FilterRowProps {
  /** rule 是已回读的持久化过滤规则。 */
  rule: MessageFilter;
  /** selected 表示该行是否正在编辑。 */
  selected: boolean;
  /** busy 阻止写请求期间重复删除。 */
  busy: boolean;
  /** onEdit 在用户选择编辑时更新父级草稿。 */
  onEdit: (rule: MessageFilter) => void;
  /** onDelete 在用户确认后执行删除。 */
  onDelete: (id: number) => Promise<void>;
}

/** FilterRow 紧凑展示单条规则和明确的编辑/删除命令。 */
const FilterRow: React.FC<FilterRowProps> = ({ rule, selected, busy, onEdit, onDelete }) => (
  <div className={`flex items-center justify-between gap-3 border-t border-gray-200 py-3 ${selected ? 'bg-emerald-50' : ''}`}>
    <div className="min-w-0">
      <p className="truncate text-sm font-medium text-gray-900">{rule.keyword}</p>
      <p className="mt-1 text-xs text-gray-500">{rule.enabled ? '已启用' : '已停用'}</p>
    </div>
    <div className="flex shrink-0 items-center gap-1">
      <button type="button" onClick={/* 当前回调选择该规则进入编辑态。 */ () => onEdit(rule)} aria-label="编辑过滤词" className="rounded p-2 text-gray-600 hover:bg-gray-100"><Check className="h-4 w-4" /></button>
      <button type="button" onClick={/* 当前回调删除用户明确选中的过滤规则。 */ () => void onDelete(rule.id)} disabled={busy} aria-label="删除过滤词" className="rounded p-2 text-gray-600 hover:bg-red-50 hover:text-red-700 disabled:opacity-50"><Trash2 className="h-4 w-4" /></button>
    </div>
  </div>
);

export default MessageFilterPanel;
