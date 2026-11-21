import { Save, Trash2 } from 'lucide-react';
import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type { Item, ItemFallbackRule } from '../api';
import type { ItemFallbackPending } from '../models';
import { deleteItemFallback, getItemFallbackPending, getItemFallbacks, resolveItemFallbackPending, saveItemFallback } from '../api';

/** ItemFallbackPanelProps 描述商品兜底配置面板的账号和本地商品候选。 */
interface ItemFallbackPanelProps {
  /** accountID 是当前选中账号；为空时面板只提示选择账号。 */
  accountID: string;
  /** items 是规则页并行读取的本地商品目录，不在此组件增加网络请求。 */
  items?: Item[];
}

/** ItemFallbackPanel 按商品编辑兜底文字与启停；服务端固定保存一次性责任。 */
const ItemFallbackPanel: React.FC<ItemFallbackPanelProps> = ({ accountID, items = [] }) => {
  // fallbacks 是商品兜底服务端配置。
  const [fallbacks, setFallbacks] = useState<ItemFallbackRule[]>([]);
  // itemChoice 保存用户明确选中的商品；目录刷新的晚到结果不会重置编辑草稿。
  const [itemChoice, setItemChoice] = useState('');
  // accountItems 只包含当前账号的本地商品，既不请求平台也不读取凭据。
  const accountItems = items.filter(/* item 是尚未按账号过滤的展示摘要。 */ item => item.cookie_id === accountID);
  // selectedItem 优先保留有效手动选择，默认选中当前目录第一项。
  const selectedItem = accountItems.some(/* item 为用于核对选择仍有效的当前账号商品。 */ item => item.item_id === itemChoice) ? itemChoice : accountItems[0]?.item_id ?? '';
  // content、setContent 控制单商品兜底文字草稿，服务端最多接受 2000 字。
  const [content, setContent] = useState('');
  // enabled、setEnabled 保存用户明确选择的规则开关，不会启用账号。
  const [enabled, setEnabled] = useState(false);
  // ready 表示账号配置已从服务器读取，防止读取失败时覆盖既有规则。
  const [ready, setReady] = useState(false);
  // busy、setBusy 阻止保存或删除完成前重复提交。
  const [busy, setBusy] = useState(false);
  // error、setError 展示当前读写失败，不持久化错误正文。
  const [error, setError] = useState('');
  // notice、setNotice 展示最近一次成功保存或删除的短暂反馈。
  const [notice, setNotice] = useState('');
  // pending、setPending 保存当前账号未知投递的非正文摘要。
  const [pending, setPending] = useState<ItemFallbackPending[]>([]);
  // reviewed、setReviewed 保存用户尚未提交的人工核对选择。
  const [reviewed, setReviewed] = useState<ItemFallbackPending | null>(null);
  // writeAbort 拥有当前账号的最后一个写操作及紧随其后的本地回读请求。
  const writeAbort = useRef<AbortController | null>(null);
  // pendingAbort 只拥有待核对摘要读取，不与配置写请求互相取消。
  const pendingAbort = useRef<AbortController | null>(null);
  // selectedRule 是从服务端列表派生出的当前商品规则。
  const selectedRule = useMemo(() => /* rule 是服务端规则列表中与当前商品相同的配置。 */ fallbacks.find(/* rule 表示当前待比较的商品兜底配置。 */ rule => rule.item_id === selectedItem), [fallbacks, selectedItem]);

  // load 在切换账号/卸载时取消商品和配置读取，旧账号响应不会写入新页面。
  const load = useCallback(/* load 读取当前账号规则，signal 在切换账号或卸载时取消旧请求。 */ async (signal: AbortSignal): Promise<void> => {
    if (!accountID) {
      setFallbacks([]);
      setPending([]);
      return;
    }
    // fallbackRows 与 pendingRows 为互不依赖的现行规则和人工核对摘要。
    const [fallbackRows, pendingRows] = await Promise.all([getItemFallbacks(accountID, { signal }), getItemFallbackPending(accountID, { signal })]);
    if (signal.aborted) return;
    setFallbacks(fallbackRows);
    setPending(pendingRows);
    setReady(true);
  }, [accountID]);

  useEffect(/* 当前副作用同步账号下的商品与兜底规则，并取消旧账号读取。 */ () => {
    // controller 让账号变化或卸载时的旧账号列表请求可被取消。
    const controller = new AbortController();
    setReady(false);
    setFallbacks([]);
    setItemChoice('');
    setError('');
    void load(controller.signal).catch(/* error 保存当前账号读取失败原因。 */ error => {
      if (!controller.signal.aborted) setError(error instanceof Error ? error.message : '读取商品规则失败');
    });
    return /* 当前清理函数取消切换账号前发出的列表读取。 */ () => controller.abort();
  }, [load]);

  useEffect(/* 当前清理函数在账号切换或卸载时取消旧账号的写请求及其反馈。 */ () => /* 外层副作用返回账号级卸载清理器。 */ () => {
    writeAbort.current?.abort();
    writeAbort.current = null;
    pendingAbort.current?.abort();
    pendingAbort.current = null;
  }, [accountID]);

  // refreshPending 取消上次摘要读取后刷新本地账本，不查询或重发闲鱼消息。
  const refreshPending = async (): Promise<void> => {
    if (!accountID) return;
    pendingAbort.current?.abort();
    // controller 让重复刷新、账号切换或卸载都能隔离旧摘要响应。
    const controller = new AbortController();
    pendingAbort.current = controller;
    try {
      // rows 是该账号经用户核对结论更新后的权威摘要列表。
      const rows = await getItemFallbackPending(accountID, { signal: controller.signal });
      if (!controller.signal.aborted) setPending(rows);
    } catch (/* refreshError 保存待核对摘要刷新故障。 */ refreshError) {
      if (!controller.signal.aborted) setError(refreshError instanceof Error ? refreshError.message : '读取待核对记录失败');
    } finally {
      if (pendingAbort.current === controller) pendingAbort.current = null;
    }
  };

  // resolvePending 保存已由用户核对的平台结果，不在本次操作中发送消息。
  const resolvePending = async (confirmedSent: boolean): Promise<void> => {
    if (!reviewed) return;
    setBusy(true);
    setError('');
    setNotice('');
    writeAbort.current?.abort();
    // controller 将核对结论写入和权威摘要回读绑定到本账号生命周期。
    const controller = new AbortController();
    writeAbort.current = controller;
    try {
      await resolveItemFallbackPending(reviewed.id, confirmedSent, { signal: controller.signal });
      if (controller.signal.aborted) return;
      // rows 是保存核对结果后仍未解决的未知发送摘要。
      const rows = await getItemFallbackPending(accountID, { signal: controller.signal });
      if (controller.signal.aborted) return;
      setPending(rows);
      setReviewed(null);
      setNotice(confirmedSent ? '已确认送达，发送保护已保留' : reviewed.template_changed && reviewed.segments_sent > 0 ? '配置已变化且已有部分送达，已结束旧投递' : '已确认未送达；后续新消息可续发未确认段');
    } catch (/* resolveError 保存人工核对写入或回读失败。 */ resolveError) {
      if (!controller.signal.aborted) setError(resolveError instanceof Error ? resolveError.message : '核对结果保存失败');
    } finally {
      if (writeAbort.current === controller) {
        writeAbort.current = null;
        setBusy(false);
      }
    }
  };

  // syncDraft 在切换商品后把独立的服务端配置放入编辑草稿，未知商品默认停用。
  useEffect(/* 当前副作用在选择商品变化时载入该商品规则草稿。 */ () => {
    setContent(selectedRule?.reply_content || '');
    setEnabled(selectedRule?.enabled || false);
  }, [selectedRule]);

  // saveDraft 在用户提交时保存单商品配置并用服务端列表回读确认。
  const saveDraft = async (): Promise<void> => {
    if (!ready || !accountID || !selectedItem) return;
    setBusy(true);
    setError('');
    setNotice('');
    writeAbort.current?.abort();
    // controller 将本次保存和随后的权威回读绑定到同一账号生命周期。
    const controller = new AbortController();
    writeAbort.current = controller;
    try {
      await saveItemFallback({ cookie_id: accountID, item_id: selectedItem, enabled, reply_content: content }, { signal: controller.signal });
      if (controller.signal.aborted) return;
      // rows 是本次写入后从服务器回读的权威配置列表。
      const rows = await getItemFallbacks(accountID, { signal: controller.signal });
      if (controller.signal.aborted) return;
      setFallbacks(rows);
      setNotice('已保存并回读商品兜底配置');
    } catch (/* saveError 保存当前保存或回读失败原因。 */ saveError) {
      if (!controller.signal.aborted) setError(saveError instanceof Error ? saveError.message : '保存失败');
    } finally {
      if (writeAbort.current === controller) {
        writeAbort.current = null;
        setBusy(false);
      }
    }
  };

  // removeRule 先停用并二次确认，删除配置不会删一次性保护账本。
  const removeRule = async (): Promise<void> => {
    if (!accountID || !selectedItem || !selectedRule || !window.confirm('删除商品兜底配置？已触发会话的发送保护会保留。')) return;
    setBusy(true);
    writeAbort.current?.abort();
    // controller 让账号切换时删除请求的反馈不写入新面板。
    const controller = new AbortController();
    writeAbort.current = controller;
    try {
      await deleteItemFallback(accountID, selectedItem, { signal: controller.signal });
      if (controller.signal.aborted) return;
      setFallbacks(current => /* current 是删除前的服务端规则；只移除当前商品配置。 */ current.filter(/* rule 是待保留或删除的商品兜底配置。 */ rule => rule.item_id !== selectedItem));
      setNotice('配置已删除，发送保护记录保留');
    } catch (/* removeError 保存本次删除失败原因。 */ removeError) {
      if (!controller.signal.aborted) setError(removeError instanceof Error ? removeError.message : '删除失败');
    } finally {
      if (writeAbort.current === controller) {
        writeAbort.current = null;
        setBusy(false);
      }
    }
  };

  if (!accountID) return <div className="py-16 text-center text-gray-500">先选择一个账号</div>;

  return (
    <section className="space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-3 border-b border-gray-200 pb-4">
        <div>
          <h2 className="text-lg font-bold text-gray-900">商品兜底回复</h2>
          <p className="mt-1 text-sm text-gray-600">在关键词、Agent、AI 和旧商品回复均未命中时使用，优先于账号默认回复。</p>
        </div>
      </div>

      <div className="max-w-3xl space-y-5">
        <label className="block text-sm font-medium text-gray-700">
          商品
          <select className="mt-2 block w-full rounded-md border border-gray-300 bg-white px-3 py-2 sm:max-w-sm" value={selectedItem} onChange={/* 当前回调切换商品配置。 */ event => setItemChoice(event.target.value)}>
            {accountItems.map(/* item 是当前账号本地商品目录中的候选。 */ item => <option key={item.item_id} value={item.item_id}>{item.item_title || item.item_id}</option>)}
          </select>
          {accountItems.length === 0 && <span className="mt-2 block text-xs text-gray-500">当前账号尚无本地商品</span>}
        </label>

        <div className="space-y-4">
          <label className="block text-sm font-medium text-gray-700">
            兜底文字
            <textarea className="mt-2 min-h-40 w-full rounded-md border border-gray-300 px-3 py-2" maxLength={2000} value={content} onChange={/* 当前回调更新当前商品兜底回复草稿。 */ event => setContent(event.target.value)} placeholder="可使用 {send_user_name}、{send_user_id}、{send_message}、{item_id}；使用 ###### 分段发送" />
            <span className="mt-1 block text-xs text-gray-500">{content.length}/2000</span>
          </label>

          <p className="text-xs text-gray-600">同一账号的同一买家、同一商品只触发一次；安全续发沿用原会话与已确认段数。</p>
          <label className="flex items-center gap-2 text-sm text-gray-800">
            <input type="checkbox" checked={enabled} onChange={/* 当前回调仅保存规则启停草稿，不启用闲鱼账号。 */ event => setEnabled(event.target.checked)} />
            启用此商品兜底规则
          </label>
          {error && <p role="alert" className="text-sm text-red-700">{error}</p>}
          {notice && <p role="status" className="text-sm text-green-700">{notice}</p>}
          <div className="flex gap-2">
            <button type="button" onClick={/* 用户明确保存当前商品兜底文字和启停状态。 */ () => void saveDraft()} disabled={busy || !ready || !selectedItem || !content.trim()} className="ios-btn-primary inline-flex items-center gap-2 rounded-xl px-4 py-2 text-sm font-semibold disabled:opacity-50">
              <Save className="h-4 w-4" /> 保存
            </button>
            {selectedRule && <button type="button" onClick={/* 用户明确确认后移除此商品规则，账本仍由服务端保留。 */ () => void removeRule()} disabled={busy} className="inline-flex items-center gap-2 rounded-md border border-gray-300 px-4 py-2 text-sm text-gray-700 disabled:opacity-50"><Trash2 className="h-4 w-4" /> 删除配置</button>}
            {selectedRule && <span className="self-center text-xs text-gray-500">{selectedRule.enabled ? '已启用' : '已停用'}</span>}
          </div>
        </div>
      </div>
      <div className="border-t border-gray-200 pt-5">
        <div className="flex items-center justify-between gap-3">
          <h3 className="font-semibold text-gray-900">发送结果待核对 <span className="text-sm font-normal text-gray-500">{pending.length}</span></h3>
          <button type="button" disabled={busy} onClick={/* 用户明确刷新本地待核对摘要，不触发闲鱼平台请求。 */ () => void refreshPending()} className="text-sm text-gray-600 underline disabled:opacity-50">刷新核对记录</button>
        </div>
        <p className="mt-1 text-sm text-gray-500">发送结果未确认 5 分钟后会进入待核对；不会自动重发。请先核对闲鱼会话。未送达的旧内容只由原会话之后的新买家消息续发。</p>
        {pending.length > 0 && <ul className="mt-3 divide-y divide-gray-200">{pending.map(/* record 是当前账号可以在平台聊天中核对的未知发送摘要。 */ record => <li key={record.id} className="flex flex-wrap items-center justify-between gap-3 py-3">
          <div className="min-w-0 text-sm"><p className="break-all font-medium text-gray-800">会话 {record.chat_id} · 商品 {record.item_id}</p><p className="mt-1 text-gray-500">已确认 {record.segments_sent}/{record.segment_count} 段{record.template_changed ? ' · 配置已变化' : ''}</p></div>
          <button type="button" disabled={busy} onClick={/* 用户先选定这条记录，再明确给出核对结论。 */ () => setReviewed(record)} className="text-sm font-bold text-blue-700 disabled:opacity-50">核对结果</button>
        </li>)}</ul>}
        {pending.length === 0 && <p className="mt-3 text-sm text-gray-500">没有需要核对的兜底回复。</p>}
      </div>

      {reviewed && <div role="dialog" aria-label="确认商品兜底发送结果" className="border-t border-amber-200 bg-amber-50 p-4 text-sm">
        <p className="font-semibold text-gray-900">请先核对闲鱼会话 {reviewed.chat_id}。</p>
        <p className="mt-1 leading-6 text-gray-700">已送达：结束这次投递。未送达：原配置未变时，后续消息可续发剩余段；如果已发过部分文字且配置已变，则结束投递。</p>
        <div className="mt-3 flex flex-wrap gap-3"><button type="button" disabled={busy} onClick={/* 用户确认平台已送达，保留会话商品的一次性保护。 */ () => void resolvePending(true)} className="rounded-md bg-emerald-700 px-3 py-2 font-semibold text-white disabled:opacity-50">已送达</button><button type="button" disabled={busy} onClick={/* 用户确认未送达，只为以后新消息保留安全续发资格。 */ () => void resolvePending(false)} className="rounded-md border border-amber-400 px-3 py-2 font-semibold text-amber-900 disabled:opacity-50">未送达</button><button type="button" disabled={busy} onClick={/* 取消核对不会改写账本保护状态。 */ () => setReviewed(null)} className="rounded-md px-3 py-2 text-gray-700">取消</button></div>
      </div>}
    </section>
  );
};

export default ItemFallbackPanel;
