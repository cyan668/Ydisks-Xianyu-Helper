// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, expect, test, vi } from 'vitest';
import { deleteItemFallback, deleteMessageFilter, getItemFallbackPending, getItemFallbacks, getMessageFilters, resolveItemFallbackPending, saveItemFallback, saveMessageFilter } from './api';
import type { ItemFallbackRule } from './models';
import ItemFallbackPanel from './components/ItemFallbackPanel';
import MessageFilterPanel from './components/MessageFilterPanel';

vi.mock('./api', /* 仅替换规则/商品 HTTP adapter，不触碰在线账号。 */ () => ({
  clearItemFallbackRecords: vi.fn(), deleteItemFallback: vi.fn(), deleteMessageFilter: vi.fn(), getItemFallbackPending: vi.fn(),
  getItemFallbacks: vi.fn(), getMessageFilters: vi.fn(), resolveItemFallbackPending: vi.fn(), saveItemFallback: vi.fn(), saveMessageFilter: vi.fn(),
}));

beforeEach(/* 每项面板测试使用隔离的本地接口替身。 */ () => {
  vi.resetAllMocks();
  vi.mocked(getItemFallbacks).mockResolvedValue([]);
  vi.mocked(getItemFallbackPending).mockResolvedValue([]);
  vi.mocked(getMessageFilters).mockResolvedValue([]);
  vi.mocked(saveItemFallback).mockResolvedValue({ success: true });
  vi.mocked(deleteItemFallback).mockResolvedValue({ success: true });
  vi.mocked(resolveItemFallbackPending).mockResolvedValue({ success: true });
  vi.mocked(saveMessageFilter).mockImplementation(/* rule 是服务端确认的同一过滤规则模型。 */ async rule => rule);
  vi.mocked(deleteMessageFilter).mockResolvedValue({ success: true });
});
afterEach(/* 卸载面板确保其取消控制器完成清理。 */ () => cleanup());

test('未选择账号不发配置请求，账号商品规则只在显式保存后启用', /* 默认保存启停和值，绝不自动发真实消息。 */ async () => {
  // rerender 用于验证先选择账号后才开始读取规则。
  const { rerender } = render(<ItemFallbackPanel accountID="" items={[]} />);
  expect(screen.getByText('先选择一个账号')).not.toBeNull();
  expect(getItemFallbacks).not.toHaveBeenCalled();
  rerender(<ItemFallbackPanel accountID="acc1" items={[{ id: 'a', cookie_id: 'acc1', item_id: 'acc1-item', item_title: 'acc1 商品' }]} />);
  await screen.findByRole('option', { name: 'acc1 商品' });
  fireEvent.change(screen.getByPlaceholderText(/使用 ###### 分段发送/), { target: { value: '第一段######第二段' } });
  fireEvent.click(screen.getByLabelText('启用此商品兜底规则'));
  fireEvent.click(screen.getByRole('button', { name: '保存' }));
  await waitFor(/* 保存按当前账号、商品和独立启停值提交。 */ () => expect(saveItemFallback).toHaveBeenCalledWith({ cookie_id: 'acc1', item_id: 'acc1-item', enabled: true, reply_content: '第一段######第二段' }, expect.objectContaining({ signal: expect.any(AbortSignal) })));
});

test('账号切换取消旧读取，商品下拉始终只含当前账号本地目录', /* 商品目录由规则页共享，本面板只读取账号规则。 */ async () => {
  // finishOld 在账号切换后手动完成旧读取，以验证晚到结果隔离。
  let finishOld!: (rows: ItemFallbackRule[]) => void;
  vi.mocked(getItemFallbacks).mockReturnValueOnce(new Promise(/* resolve 为 acc1 的迟到兜底列表。 */ resolve => { finishOld = resolve; })).mockResolvedValueOnce([]);
  // itemRows 包含两个账号的本地商品，面板只能展示当前账号一侧。
  const itemRows = [
    { id: 'a', cookie_id: 'acc1', item_id: 'acc1-item', item_title: 'acc1 商品' },
    { id: 'b', cookie_id: 'acc2', item_id: 'acc2-item', item_title: 'acc2 商品' },
  ];
  // rerender 切换到第二个账号并触发取消旧读取。
  const { rerender } = render(<ItemFallbackPanel accountID="acc1" items={itemRows} />);
  // oldSignal 用来断言第一账号读取在切换时被 AbortController 取消。
  const oldSignal = vi.mocked(getItemFallbacks).mock.calls[0][1]?.signal;
  rerender(<ItemFallbackPanel accountID="acc2" items={itemRows} />);
  await screen.findByRole('option', { name: 'acc2 商品' });
  expect(oldSignal?.aborted).toBe(true);
  await act(/* 旧规则列表迟到后仍不能替换账号 2 的商品候选。 */ async () => finishOld([{ cookie_id: 'acc1', item_id: 'acc1-old', enabled: true, reply_content: '旧' }]));
  expect(screen.getByRole('option', { name: 'acc2 商品' })).not.toBeNull();
  expect(screen.queryByRole('option', { name: 'acc1 商品' })).toBeNull();
});

test('过滤规则表单提交单一 action，创建后按用途分栏回读', /* 通知过滤不合并到跳过回复动作。 */ async () => {
  render(<MessageFilterPanel accountID="acc1" />);
  fireEvent.click(screen.getByRole('button', { name: '新增过滤词' }));
  fireEvent.change(screen.getByLabelText('包含词'), { target: { value: '验证码' } });
  fireEvent.change(screen.getByLabelText('用途'), { target: { value: 'skip_notify' } });
  fireEvent.click(screen.getByRole('button', { name: '保存' }));
  await waitFor(/* action 与 cookie_id 原样传给 adapter。 */ () => expect(saveMessageFilter).toHaveBeenCalledWith(expect.objectContaining({ cookie_id: 'acc1', keyword: '验证码', action: 'skip_notify', enabled: true }), expect.objectContaining({ signal: expect.any(AbortSignal) })));
});

test('未知发送先由用户核对，未送达结论不会立即触发重发', /* 本面板只有状态更新端口，不调用聊天发送能力。 */ async () => {
  vi.mocked(getItemFallbackPending).mockResolvedValue([{ id: 7, cookie_id: 'acc1', chat_id: 'chat-1', item_id: 'item-1', segments_sent: 1, segment_count: 2, template_changed: false }]);
  render(<ItemFallbackPanel accountID="acc1" items={[]} />);
  await screen.findByText('会话 chat-1 · 商品 item-1');
  fireEvent.click(screen.getByRole('button', { name: '核对结果' }));
  expect(screen.getByRole('dialog', { name: '确认商品兜底发送结果' })).not.toBeNull();
  fireEvent.click(screen.getByRole('button', { name: '未送达' }));
  await waitFor(/* 只提交人工确认账本状态，接口语义不包含旧消息发送。 */ () => expect(resolveItemFallbackPending).toHaveBeenCalledWith(7, false, expect.objectContaining({ signal: expect.any(AbortSignal) })));
});
