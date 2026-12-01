import { createTaskUI } from '/tasks.js';
import { saveMarkdown } from '/native.js';
import { createCompanionUI } from '/companion.js';
import { createRoleProposalsUI } from '/role-proposals.js';
import { createTopicsUI } from '/topics.js';
import { createLifeUI } from '/life.js';
import { createTurnsUI, splitReply } from '/turns.js';
import { createActivitiesUI } from '/activities.js';
import { createNativeCare } from '/native-care.js';
import { createVoiceUI } from '/voice.js';
import { createDeviceAuth } from '/device-auth.js';
import { createModelConfigs } from '/model-configs.js';
import { createChannelSettings } from '/channels.js';
import { createHostTools } from '/host-tools.js';
import { createChatInput } from '/chat-input.js';
import { collectSources, sourceURL, sourceLocation } from '/sources.js';
import { createReadingPosition } from '/reading-position.js';
import { mountTurn, mountTool, mountReasoning } from '/dist/model-thinking.js';
import { mountModelThinking } from '/model-thinking-host.js';
import { createShellBridge, installedAndroidVersion } from '/shell-bridge.js';
import { inNativeShell } from '/native-capabilities.js';
import { attachGeneratedImage, watchImageJob } from '/generated-image.js';
import { coursewareResult, describeTool, searchResults, workspaceFileResult } from '/tool-view.js';
import { createUIRenderer } from '/ui/render.js';
import { applyPresentationEffect, renderPresentation } from '/ui/presentation.js';
import { createDesktopWorkspace } from '/desktop-workspace.js';
import { createMarkdownRenderer } from '/markdown.js';
import { createLocalAgentUI } from '/local-agent-ui.js';
import { createCoursewareUI } from '/courseware.js';
import { adoptTransportInfo, createTransportState, observeTransport, transportFailed, transportHeaders, transportNetworkChanged } from '/transport.js';
const $ = id => document.getElementById(id);
const ui = Object.fromEntries(['sidebar','drawer-scrim','menu','rail-toggle','new-chat','sessions','session-count','logout','chat-title','connection-label','demo-badge','conversation','welcome','messages','prompt','composer','send','stop','notice','model-label','login-overlay','login-form','access-token','login-button','login-error','settings','settings-dialog','close-settings','connection-info','reset-chat','delete-session','offline-banner','install'].map(id => [id, $(id)]));
for (const id of ['memory-open','memory-count','role-open','memory-dialog','memory-close','memory-role-name','memory-list','memory-form','memory-content','memory-status','memory-save','memory-cancel-edit','memory-form-label','memory-export','memory-message','role-dialog','role-close','role-id-label','role-title','role-form','role-file','role-content','role-save','role-skills','role-message','compact-context','compact-message','summary-details','summary-content']) ui[id] = $(id);
const storage = {
  get(key) { try { return sessionStorage.getItem(key); } catch { return null; } },
  set(key, value) { try { sessionStorage.setItem(key, value); } catch {} },
  remove(key) { try { sessionStorage.removeItem(key); } catch {} }
};
function createAdvancedAgentSettings() {
  const section=document.createElement('section');section.className='agent-management';section.setAttribute('aria-labelledby','agent-management-title');
  const title=document.createElement('h3');title.id='agent-management-title';title.textContent='Agent 高级管理';
  const personal=document.createElement('div');personal.className='agent-management-actions';
  const details=document.createElement('details'),summary=document.createElement('summary'),actions=document.createElement('div');summary.textContent='审核、授权与资料';actions.className='agent-management-actions';details.append(summary,actions);
  const definitions=[
    ['role-open','编辑角色','手动修改人设、规则和交流风格',personal],
    ['memory-open','管理记忆','手动添加、修改、审核或删除长期记忆',personal],
    ['role-proposals-open','角色变更审核','决定是否应用助手提出的长期风格变化'],
    ['care-open','主动陪伴','开启、暂停或调整主动消息与手机通知'],
    ['courseware-open','学习资料','上传课件并发起分析、讲解或测试'],
    ['local-agent-open','远程执行端','查看云端可调用的电脑执行端与运行任务']
  ];
  const items=[];
  for(const [targetID,label,note,container=actions] of definitions){const target=$(targetID);if(!target)continue;const button=document.createElement('button');button.type='button';button.className='agent-management-entry';const strong=document.createElement('strong'),small=document.createElement('small');strong.textContent=label;small.textContent=note;button.append(strong,small);button.addEventListener('click',()=>{ui['settings-dialog'].close();target.click();});container.append(button);items.push([button,target]);}
  section.append(title,personal,details);$('conversation-management').append(section);
  return {refresh(){for(const [button,target] of items)button.disabled=target.disabled;}};
}
const nativeShell = /ChatAgentAndroid\//.test(navigator.userAgent);
if (nativeShell) document.body.dataset.nativeInsets = '';
const persistent = {
  get() { try { return localStorage.getItem('chat-token') || ''; } catch { return ''; } },
  save(token) { localStorage.setItem('chat-token', token); },
  clear() { try { localStorage.removeItem('chat-token'); } catch {} }
};
async function nativeAuth() {
  if (!nativeShell || window.ChatAndroidAuth) return window.ChatAndroidAuth;
  await new Promise(resolve => {
    const ready = () => { clearTimeout(timer); window.removeEventListener('chat-native-ready', ready); resolve(); };
    const timer = setTimeout(ready, 5000);
    window.addEventListener('chat-native-ready', ready);
  });
  return window.ChatAndroidAuth;
}
async function rememberToken(token, checkCurrent) {
  checkCurrent(); persistent.clear(); storage.remove('chat-token');
  // Only short-lived device sessions enter the native updater vault.
  if (nativeShell && token.startsWith('dvc1_')) {
    const auth = await nativeAuth(); checkCurrent();
    if (!auth) throw new Error('客户端设备会话存储未就绪，请刷新后重试。');
    await auth.save(token); checkCurrent();
  }
}

function forgetToken() {
  storage.remove('chat-token'); persistent.clear();
  if (nativeShell) window.ChatAndroidAuth?.forget().catch(() => notice('清除本机登录信息失败，请重试退出登录。'));
}
const state = { token: storage.get('chat-token') || '', current: null, sessions: [], config: null, loading: false, streaming: false, external: false, stopping: false, controller: null, follow: true, transport: createTransportState(nativeShell ? 'securewire' : 'http') };
let chatInput = null;
let interactiveUI = null, historyRevision = 0, uiFloor = 0, uiSourceMessages = [];
const workspace = createDesktopWorkspace();
const richText = createMarkdownRenderer({copyText,notice});
const richMessages = new Map();
const reasoningViews = new Map();
const expandedTurnProcesses = new Set();
Object.assign(state, { roles: [], roleID: 'companion', memories: [], memoryFilter: 'pending', memoryEditing: null, roleDocument: null, summary: null, compacting: false, replyRhythm: 'default' });
const deviceAuth = createDeviceAuth({state,onToken:token=>connect(token,'device'),onError:handleError,adminRequest:json});
const modelConfigs = createModelConfigs({state,json,onChanged:()=>chatInput.refreshOptions(),onError:handleError});
const channelUI = createChannelSettings({json,getSessions:()=>state.sessions,getCurrent:()=>state.current,onLinked:async()=>{await refreshSessions();await turnUI.refresh();},onError:handleError});
const hostTools = createHostTools({state,json,onError:handleError});
const advancedAgentSettings = createAdvancedAgentSettings();
const taskUI = createTaskUI({ state, request, json, roleName, drawer, onError: handleError });
const companionUI = createCompanionUI({ state, json, drawer, onError: handleError });
const roleProposalsUI = createRoleProposalsUI({state,json,drawer,onError:handleError});
const topicsUI=createTopicsUI({state,json,drawer,onError:handleError,onOpenSession:id=>selectSession(id)});
const nativeCare = createNativeCare({state});
const shellBridge = createShellBridge({ onNotice: handleError });
const voiceUI = createVoiceUI({ state, request, notice, restoreDraft, onError: handleError });
const lifeUI = createLifeUI({ state, json, drawer, onError: handleError, onOpenSession: id => selectSession(id), onCareReady: (role,items)=>nativeCare.deliver(role,items) });
const turnUI = createTurnsUI({ state, json, storage, onError: handleError, onHistory: applyTurnHistory, onState: updateUI, onSettled: refreshAfterTurn, createSession: createRemoteSession, onDraftRestore: restoreTurnDraft, onAccepted: payload=>chatInput?.accepted(payload) });
const activitiesUI = createActivitiesUI({ state, json, drawer, onError: handleError, onContinue: openActivityChat, onChanged: () => turnUI.refresh() });
const localAgentUI = createLocalAgentUI({state,json,drawer,onError:handleError});
const coursewareUI = createCoursewareUI({state,json,drawer,fetchBytes,openArtifact,openSource,onDraft:restoreDraft,onError:handleError,roleName});
chatInput = createChatInput({state,request,json,createSession:createRemoteSession,notice,onChange:updateUI,onImageLoad:()=>scrollBottom()});
// The React panel replaces what the person sees and clicks, not who owns the
// choice: chat-input.js keeps the selects authoritative and the panel talks to
// it through modelState/applyModelSelection. A bundle that fails to load leaves
// the selects in place, so this can never break the composer.
void mountModelThinking({ host: $('model-thinking-host'), chatInput });

const dialogStack = [];
const nativeShowModal = HTMLDialogElement.prototype.showModal;
HTMLDialogElement.prototype.showModal = function () {
  nativeShowModal.call(this);
  const previous = dialogStack.indexOf(this);
  if (previous >= 0) dialogStack.splice(previous, 1);
  dialogStack.push(this);
};
window.chatDismissTopLayer = () => {
  while (dialogStack.length && !dialogStack.at(-1).open) dialogStack.pop();
  const dialog = dialogStack.at(-1) || document.activeElement?.closest('dialog[open]') || [...document.querySelectorAll('dialog[open]')].at(-1);
  if (dialog) { dialog.close(); return true; }
  if (!$('desktop-workbench-scrim').hidden) { $('desktop-workbench-close').click(); return true; }
  if (!$('drawer-scrim').hidden) { drawer(false); return true; }
  return false;
};

function bindActionPanel(triggerID, dialogID, placement) {
  const trigger = $(triggerID), dialog = $(dialogID);
  const viewport = window.visualViewport;
  function position() {
    if (!dialog.open) return;
    if (dialog.classList.contains('chat-sheet') && window.matchMedia('(max-width: 760px)').matches) {
      dialog.style.removeProperty('left');
      dialog.style.removeProperty('top');
      dialog.style.removeProperty('max-height');
      return;
    }
    const rect = trigger.getBoundingClientRect();
    const top = viewport?.offsetTop || 0;
    const left = viewport?.offsetLeft || 0;
    const width = viewport?.width || window.innerWidth;
    const height = viewport?.height || window.innerHeight;
    const panelWidth = dialog.offsetWidth;
    const x = placement === 'below' ? rect.right - panelWidth : rect.left;
    dialog.style.left = Math.max(left + 12, Math.min(x, left + width - panelWidth - 12)) + 'px';
    const space = placement === 'below' ? top + height - rect.bottom : rect.top - top;
    dialog.style.maxHeight = Math.max(1, space - 16) + 'px';
    dialog.style.top = (placement === 'below' ? rect.bottom + 6 : Math.max(top + 8, rect.top - dialog.offsetHeight - 6)) + 'px';
  }
  trigger.addEventListener('click', () => {
    for (const button of dialog.querySelectorAll('[data-forward]')) button.disabled = $(button.dataset.forward).disabled;
    dialog.showModal();
    position();
  });
  dialog.addEventListener('click', event => {
    const button = event.target.closest('button');
    if (button) {
      dialog.close();
      if (button.dataset.forward) $(button.dataset.forward).click();
    } else if (event.target === dialog) {
      const rect = dialog.getBoundingClientRect();
      if (event.clientX < rect.left || event.clientX > rect.right || event.clientY < rect.top || event.clientY > rect.bottom) dialog.close();
    }
  });
  window.addEventListener('resize', position);
  viewport?.addEventListener('resize', position);
  viewport?.addEventListener('scroll', position);
}
bindActionPanel('image-add','composer-materials','above');
bindActionPanel('mobile-chat-more','mobile-chat-menu','below');
$('pick-courseware').addEventListener('click', () => {
  $('composer-materials').close();
  $('courseware-open').click();
});
$('mobile-new-chat').addEventListener('click', () => ui['new-chat'].click());
const updateMobileViewport = () => {
  const viewport = window.visualViewport;
  const style = document.documentElement.style;
  if (viewport && viewport.scale === 1) {
    style.setProperty('--chat-visible-height', viewport.height + 'px');
    style.setProperty('--chat-viewport-bottom', Math.max(0, window.innerHeight - viewport.height - viewport.offsetTop) + 'px');
  } else {
    style.removeProperty('--chat-visible-height');
    style.removeProperty('--chat-viewport-bottom');
  }
};
window.visualViewport?.addEventListener('resize', updateMobileViewport);
window.visualViewport?.addEventListener('scroll', updateMobileViewport);
updateMobileViewport();
interactiveUI = createUIRenderer({onSubmit:submitUIAnswer,onExpand:(node,meta)=>workspace.expand(node,meta),onPlace:node=>workspace.placement(node),canSubmit:uiSubmitPermission});
// A manual connection owns authentication immediately, even while native restore awaits.
let authEpoch = 0, connectionWork = Promise.resolve(), connectionAbort = null, renewalWork = null;
const staleAuth = () => new DOMException('认证请求已过期', 'AbortError');
let sessionSelection = 0;
let nativeSessionRequest = '';
let nativeSessionRetry = 0;

function retryNativeSessionRequest() {
  clearTimeout(nativeSessionRetry);
  nativeSessionRetry = window.setTimeout(() => {
    nativeSessionRetry = 0;
    void openNativeSessionRequest().catch(handleError);
  }, 250);
}

async function openNativeSessionRequest() {
  const id = nativeSessionRequest;
  if (!id || !state.token || !state.sessions.length) return;
  if (state.loading || state.submitting || state.compacting || state.imageBusy) {
    retryNativeSessionRequest();
    return;
  }
  const item = state.sessions.find(value => value.id === id);
  if (!item || item.unavailable) {
    nativeSessionRequest = '';
    notice('通知对应的会话已不可用。');
    return;
  }
  await selectSession(id);
  if (state.current === id) nativeSessionRequest = '';
  else retryNativeSessionRequest();
}

window.addEventListener('chat-native-open-session', event => {
  const id = String(event.detail?.session_id || '');
  if (!/^[A-Za-z0-9_-]{1,128}$/.test(id)) return;
  nativeSessionRequest = id;
  void openNativeSessionRequest().catch(handleError);
});
let installPrompt;

function notice(text = '') {
  ui.notice.textContent = text;
  ui.notice.hidden = !text;
}
function drawer(open) {
  ui.sidebar.classList.toggle('open', open);
  ui['drawer-scrim'].hidden = !open;
  ui.menu.setAttribute('aria-expanded', String(open));
}
function updateUI() {
  document.querySelector('.app-shell').inert = !ui['login-overlay'].hidden;
  const busy = state.streaming || state.external || state.compacting;
  const locked = !state.token || !ui['login-overlay'].hidden || state.loading;
  ui.prompt.disabled = locked || state.compacting;
  ui.send.hidden = false;
  const supplement = $('supplement-send');
  if (supplement) {
    supplement.hidden = !state.streaming || !state.current || !ui.prompt.value.trim() || Boolean(state.draftImageCount);
    supplement.disabled = locked || state.compacting || state.submitting || state.submitUnknown || state.imageBusy;
  }
  ui.send.disabled = locked || state.compacting || state.submitting || state.submitUnknown || state.imageBusy || !chatInput?.ready() || (!ui.prompt.value.trim() && !state.draftImageCount);
  ui.send.setAttribute('aria-label', state.submitting ? '正在提交消息' : busy ? '发送到消息队列' : '发送消息');
  ui.stop.hidden = !(busy || state.queuedCount);
  // While a turn runs, send is still useful (it queues) but is no longer the
  // primary action: stop takes that slot, and send steps back instead of sitting
  // next to it looking equally important.
  ui.send.classList.toggle('is-queued', busy || Boolean(state.queuedCount));
  ui.stop.disabled = state.stopping || !state.current;
  const navigationLocked = locked || busy || state.submitting || state.submitUnknown || state.imageBusy;
  ui['new-chat'].disabled = navigationLocked;
  $('mobile-new-chat').disabled = navigationLocked;
  ui['reset-chat'].disabled = navigationLocked || Boolean(state.queuedCount) || !state.current;
  ui['delete-session'].disabled = navigationLocked || Boolean(state.queuedCount) || !state.current;
  ui.logout.disabled = state.submitting || state.loading;
  for (const id of ['memory-open','role-open']) ui[id].disabled = navigationLocked;
  $('tasks-open').disabled = navigationLocked;
  $('companion-open').disabled = navigationLocked;
  $('role-proposals-open').disabled = navigationLocked;
  ui['compact-context'].disabled = navigationLocked || Boolean(state.queuedCount) || !state.current;
  ui.conversation.setAttribute('aria-busy', String(busy || state.loading));
  ui.sessions.querySelectorAll('button:not(.session-delete)').forEach(button => { button.disabled = navigationLocked; });
  ui['connection-label'].textContent = state.transport.phase === 'offline' ? '网络离线 · 状态会在恢复后同步' : state.transport.phase === 'reconnecting' ? '正在重新连接 · 不会重复提交' : state.loading ? '正在读取会话' : state.submitting ? '正在提交，你可以继续输入' : busy ? '正在回复，可以继续输入或停止' : state.config ? state.config.demo ? '本地演示 · 未连接真实模型' : '已连接 · 随时可以开始' : '等待连接';
  ui['connection-label'].parentElement.dataset.quiet = String(Boolean(state.config && !state.config.demo &&
    !['offline', 'reconnecting'].includes(state.transport.phase) && !state.loading && !state.submitting && !busy));
  lifeUI.lock();
  topicsUI.lock();
  activitiesUI.lock();
  localAgentUI.update();
  coursewareUI.update();
  voiceUI.lock();
  chatInput?.lock();
  interactiveUI?.reconcileResponses(answerTurns(turnUI.pendingSnapshot().turns),turnUI.pendingSnapshot().pending);
  interactiveUI?.update();
}

function uiSubmitPermission(context) {
  if (!state.token || !ui['login-overlay'].hidden || context.session !== state.current || context.role !== state.roleID) return '请在原会话中登录后提交';
  if (!context.eligible || context.messageIndex < uiFloor) return '这条互动已过期或回答尚未完成';
  if (state.loading || state.streaming || state.external || state.compacting || state.submitting || state.submitUnknown || state.queuedCount || state.queuePaused || state.stopping || state.imageBusy) return '请先等待当前回复和队列完成';
  if (ui.prompt.value.trim() || chatInput?.hasUnsentImages()) return '输入框还有草稿，请先发送或清空';
  return chatInput?.ready() ? true : '模型选项尚未就绪';
}
async function submitUIAnswer({content,context}) {
  const allowed=uiSubmitPermission(context);
  if (allowed!==true) { notice(allowed); return {status:'rejected'}; }
  const epoch=authEpoch, session=state.current, role=state.roleID;
  const options=chatInput.selection();
  state.follow=false;
  await turnUI.submit(content,'auto',false,options);
  if (epoch!==authEpoch || session!==state.current || role!==state.roleID) return {status:'stale'};
  const snapshot=turnUI.pendingSnapshot();
  const pending=snapshot.pending?.content===content ? snapshot.pending : null;
  const accepted=[...snapshot.turns].reverse().find(t=>t.content===content);
  return {request_id:pending?.request_id || accepted?.id,status:pending?.phase || accepted?.status || 'rejected'};
}
function clearInteractiveUI() {
  historyRevision++; workspace.reset(); interactiveUI?.syncScope('', ''); richMessages.clear(); for (const view of reasoningViews.values()) view.destroy(); reasoningViews.clear(); uiFloor=0; uiSourceMessages=[];
}
function answerTurns(turns) {
  // The queue trims old payloads but retains their committed message ranges.
  // UI answers never merge, so the original user envelope remains recoverable.
  return turns.map(t=>!t.content && t.batch_id===t.id && uiSourceMessages[t.start_index]?.role==='user'
    ? {...t,content:uiSourceMessages[t.start_index].content} : t);
}

async function renewDeviceSession() {
  if (renewalWork) return renewalWork;
  const stamp=authEpoch;
  const work=(async()=>{
    const token=await deviceAuth.refresh();
    const check=()=>{if(stamp!==authEpoch||state.authKind!=='device')throw staleAuth();};
    check();state.token=token;await rememberToken(token,check);return token;
  })();
  renewalWork=work;
  try{return await work;}finally{if(renewalWork===work)renewalWork=null;}
}
async function request(path, options = {}) {
  const epoch = authEpoch, token = state.token;
  const {deviceRetried=false,...fetchOptions}=options;
  let response;
  try {
    response = await fetch(path, { signal: connectionAbort?.signal, ...fetchOptions, headers: { 'Authorization': `Bearer ${token}`, ...transportHeaders(state.transport), ...(fetchOptions.body ? { 'Content-Type': 'application/json' } : {}), ...fetchOptions.headers }, cache: 'no-store' });
  } catch (error) {
    if (epoch === authEpoch && token === state.token && error.name !== 'AbortError') { transportFailed(state.transport); updateUI(); }
    throw error;
  }
  if (epoch !== authEpoch || token !== state.token) throw staleAuth();
  const transportObservation = observeTransport(state.transport,response);
  if (transportObservation.changed) queueMicrotask(() => window.dispatchEvent(new CustomEvent('chat-transport-resync',{detail:transportObservation})));
  if(response.status===401 && state.authKind==='device' && !deviceRetried){
    try {await renewDeviceSession();}
    catch(error){
      if(epoch!==authEpoch)throw staleAuth();
      if(['device_pending','device_revoked'].includes(error.code)){logout();deviceAuth.showError(error);throw staleAuth();}
      throw error;
    }
    if(epoch!==authEpoch)throw staleAuth();
    // Authentication rejected before the handler ran; retry exactly once.
    return request(path,{...fetchOptions,deviceRetried:true});
  }
  if (!response.ok) {
    const body = await response.json().catch(() => ({}));
    if (epoch !== authEpoch || token !== state.token) throw staleAuth();
    const error = new Error(body.error || `请求失败（${response.status}）`);
    error.status = response.status; error.code=body.code;
    throw error;
  }
  return response;
}

async function json(path, options) {
  const epoch = authEpoch;
  const response = await request(path, options), token = state.token;
  const value = await response.json();
  if (epoch !== authEpoch || token !== state.token) throw staleAuth();
  return value;
}
function handleError(error) {
  if (error.name === 'AbortError') return;
  if (error.status === 401) { logout(); ui['login-error'].textContent = '口令已失效，请重新连接。'; ui['login-error'].hidden = false; }
  else notice(error.message || '连接失败，请稍后重试。');
}
function logout() {
  closeToolApproval();
  shownApprovals.clear();
  if (artifactDialog.open) artifactDialog.close();
  releaseArtifactView();
  clearTimeout(nativeSessionRetry); nativeSessionRetry = 0;
  clearInteractiveUI();
  deviceAuth.logout(state.token);
  authEpoch++; connectionAbort?.abort(); connectionAbort = null;
  ui['login-button'].disabled = false; ui['login-button'].textContent = '进入 chat-agent →';
  voiceUI.clear();
  taskUI.clear();
  companionUI.clear();
  roleProposalsUI.clear(); topicsUI.clear();
  lifeUI.clear();
  nativeCare.clear();
  activitiesUI.clear();
  turnUI.clear(); sessionSelection++;
  chatInput.clear();
  state.controller?.abort();
  forgetToken();
  storage.remove('chat-session');
  state.token = ''; state.authKind = ''; state.current = null; state.config = null; state.external = false; state.loading = false; state.compacting = false; state.stopping = false;
  modelConfigs.clear();
  state.roles = []; state.roleID = 'companion'; state.memories = []; state.roleDocument = null; state.memoryEditing = null; state.summary = null;
  for (const id of ['memory-dialog','role-dialog','settings-dialog']) ui[id].close();
  ui['memory-list'].replaceChildren(); ui['role-content'].value = ''; ui['memory-content'].value = ''; ui['role-skills'].replaceChildren(); ui['memory-count'].hidden = true;
  clearMessageViews(); ui.sessions.replaceChildren();
  ui.welcome.hidden = false; ui['login-overlay'].hidden = false;
  void refreshSurfaces();
  ui['access-token'].value = ''; ui['login-error'].hidden = true;
  ui['chat-title'].textContent = '新的开始'; ui['demo-badge'].hidden = true;
  ui['session-count'].textContent = '0';
  drawer(false); notice(); updateUI();
  ui['access-token'].focus();
}

function connect(token, authKind = 'owner') {
  if(authKind!=='device')deviceAuth.cancel();
  const epoch = ++authEpoch;
  connectionAbort?.abort();
  ui['login-button'].disabled = true;
  ui['login-button'].textContent = '正在连接…';
  ui['login-error'].hidden = true;
  // Finish the superseded attempt before a new one mutates shared panels.
  connectionWork = connectionWork.catch(() => {}).then(async () => {
    if (epoch !== authEpoch) return;
    const controller = new AbortController(); connectionAbort = controller;
    const checkCurrent = () => { if (epoch !== authEpoch) throw staleAuth(); };
    const step = async promise => { const value = await promise; checkCurrent(); return value; };
    state.token = token; state.authKind = authKind;
    try {
      state.config = await step(json('/api/status'));
      if (adoptTransportInfo(state.transport,state.config.transport)) window.dispatchEvent(new CustomEvent('chat-transport-resync'));
      await rememberToken(token, checkCurrent).catch(error => { checkCurrent(); notice(error.message || '无法记住登录状态'); });
      checkCurrent();
      ui['access-token'].value = '';
      ui['login-overlay'].hidden = true;
      ui['demo-badge'].hidden = !state.config.demo;
      ui['model-label'].textContent = state.config.model;
      await step(chatInput.refreshOptions());
      await step(loadRoles());
      await step(refreshSessions());
      // The permission preset lives beside the composer now, so it loads with the
      // conversation instead of waiting for the settings dialog to open.
      void hostTools.refresh();
      const requested = state.sessions.find(item => item.id === nativeSessionRequest && !item.unavailable);
      const remembered = storage.get('chat-session');
      const selected = requested || state.sessions.find(item => item.id === remembered) || state.sessions[0];
      if (selected && !selected.unavailable) await step(selectSession(selected.id));
      else { updateUI(); taskUI.refresh().catch(handleError); }
      if (requested) nativeSessionRequest = '';
      await step(refreshMemoryCount());
      await step(lifeUI.refresh({ auto: false }));
      nativeCare.refresh();
      deviceAuth.refreshManagement();
      await step(activitiesUI.refresh());
      if (state.config.demo) notice('当前为本地演示模式，回复用于体验界面，没有调用真实模型。');
    } catch (error) {
      if (epoch !== authEpoch || error.name === 'AbortError') return;
      ui['login-overlay'].hidden = false;
      ui['login-error'].textContent = error.status === 401 ? '口令不正确，请再试一次。' : '无法连接服务，请确认服务已启动且网络可用。';
      ui['login-error'].hidden = false;
      if (error.status === 401) { forgetToken(); state.token = ''; }
    } finally {
      if (connectionAbort === controller) connectionAbort = null;
      if (epoch === authEpoch) {
        ui['login-button'].disabled = false;
        ui['login-button'].textContent = '进入 chat-agent →';
        updateUI();
      }
    }
  });
  return connectionWork;
}

function sessionDate(value) {
  const date = new Date(value);
  if (date.toDateString() === new Date().toDateString()) return '今天';
  return date.toLocaleDateString('zh-CN', { month: 'numeric', day: 'numeric' });
}
// Sessions arrive newest-first, so a heading is emitted whenever the bucket changes
// rather than by pre-grouping: the filtered list stays a single pass and the order the
// server chose is preserved.
function sessionBucket(value) {
  const date = new Date(value);
  const today = new Date();
  if (date.toDateString() === today.toDateString()) return '今天';
  const yesterday = new Date(today);
  yesterday.setDate(today.getDate() - 1);
  if (date.toDateString() === yesterday.toDateString()) return '昨天';
  return '更早';
}
function renderSessions() {
  ui.sessions.replaceChildren();
  ui['session-count'].textContent = String(state.sessions.length);
  if (!state.sessions.length) {
    const empty = document.createElement('p'); empty.className = 'list-empty'; empty.textContent = '还没有会话，聊点什么吧。'; ui.sessions.append(empty);
  }
  const filter=($('session-filter')?.value || '').trim().toLocaleLowerCase();
  const visible=state.sessions.filter(item=>!filter || `${item.title || ''} ${roleName(item.role_id || 'companion')} ${item.channel?.platform || ''}`.toLocaleLowerCase().includes(filter));
  if (filter && !visible.length) { const empty=document.createElement('p'); empty.className='list-empty'; empty.textContent='没有匹配的会话标题'; ui.sessions.append(empty); }
  let bucket = '';
  for (const item of visible) {
    const next = sessionBucket(item.updated_at);
    if (next !== bucket) {
      bucket = next;
      const heading = document.createElement('p');
      heading.className = 'list-heading session-group';
      heading.textContent = bucket;
      ui.sessions.append(heading);
    }
    const row = document.createElement('div');
    row.className = `session-row${item.id === state.current ? ' active-row' : ''}`;
    const button = document.createElement('button');
    button.className = `session-item${item.id === state.current ? ' active' : ''}`;
    button.title = item.title;
    const icon = document.createElementNS('http://www.w3.org/2000/svg', 'svg'); icon.setAttribute('viewBox', '0 0 24 24'); icon.setAttribute('aria-hidden', 'true');
    const path = document.createElementNS(icon.namespaceURI, 'path'); path.setAttribute('d', 'M4 4h16v12H9l-5 4V4z'); icon.append(path);
    const label = document.createElement('span'); label.className = 'session-text'; label.textContent = item.title;
    const date = document.createElement('span'); date.className = 'session-date'; date.textContent = item.active ? '生成中' : sessionDate(item.updated_at);
    button.append(icon, label);
    if(item.channel){const badge=document.createElement('span');badge.className='session-channel';badge.textContent=item.channel.platform==='qq-official'?'QQ':item.channel.platform==='onebot'?'QQ兼容':'IM';badge.title=`${badge.textContent} · ${item.channel.conversation_kind==='group'?'群聊':'私聊'}`;button.append(badge);}
    button.append(date);
    button.addEventListener('click', () => selectSession(item.id).catch(handleError));
    const remove = document.createElement('button');
    remove.className = 'session-delete'; remove.type = 'button';
    remove.setAttribute('aria-label', `删除会话 ${item.title}`); remove.title = '删除这个会话';
    remove.textContent = '×';
    remove.disabled = item.active;
    remove.addEventListener('click', event => { event.stopPropagation(); deleteSession(item).catch(handleError); });
    row.append(button, remove);
    ui.sessions.append(row);
  }
  updateUI();
  const current = state.sessions.find(item => item.id === state.current);
  ui['chat-title'].textContent = current?.title || '新的开始';
}
async function refreshSessions() { state.sessions = await json('/api/sessions'); renderSessions(); }

// Deleting a conversation removes its journal on the server. Role-scoped memory
// and shared activities belong to the role and stay untouched.
async function deleteSession(item) {
  const label = item.title || '这个会话';
  if (!confirm(`删除「${label}」？对话记录会从服务器移除，角色长期记忆和共同活动不受影响。此操作无法撤销。`)) return;
  await json(`/api/sessions/${encodeURIComponent(item.id)}`, { method: 'DELETE' });
  const wasCurrent = state.current === item.id;
  state.sessions = state.sessions.filter(s => s.id !== item.id);
  if (wasCurrent) {
    clearInteractiveUI(); turnUI.detach(); sessionSelection++;
    chatInput.discard();
    state.current = null;
    clearMessageViews(); ui.welcome.hidden = false;
    ui['chat-title'].textContent = '新的开始';
  }
  renderSessions();
}

async function copyText(text, button) {
  try {
    if (navigator.clipboard?.writeText) await navigator.clipboard.writeText(text);
    else {
      const input=document.createElement('textarea'); input.className='sr-only'; input.value=text; document.body.append(input); input.select();
      const copied=document.execCommand('copy'); input.remove(); if (!copied) throw new Error('clipboard unavailable');
    }
    const label=button.textContent; button.textContent='已复制'; setTimeout(()=>{if(button.isConnected)button.textContent=label;},1500);
  } catch { notice('暂时无法复制，请长按或选中文字复制。'); }
}

const historyCards = new WeakMap();

function clearMessageViews() {
  for (const node of ui.messages.children) historyCards.get(node)?.destroy();
  ui.messages.replaceChildren();
}

function reconcileChildren(parent, desired) {
  const keep = new Set(desired);
  for (const node of [...parent.childNodes]) if (!keep.has(node)) node.remove();
  let cursor = parent.firstChild;
  for (const node of desired) {
    if (node === cursor) cursor = cursor.nextSibling;
    else parent.insertBefore(node, cursor);
  }
}

function card(role, key) {
  ui.welcome.hidden = true;
  const article = document.createElement('article'); article.className = `message ${role}`; article.dataset.role = role;
  if (key) article.dataset.messageId = key;
  let result;
  const frame = mountTurn(article, {
    role, label: roleName(), processLabel: '查看过程', expanded: false, hasProcess: role === 'assistant' && !!key,
    onToggle: () => {
      if (expandedTurnProcesses.has(key)) expandedTurnProcesses.delete(key);
      else {
        expandedTurnProcesses.add(key);
        if (expandedTurnProcesses.size > 256) expandedTurnProcesses.delete(expandedTurnProcesses.values().next().value);
      }
      renderProcess();
    }
  });
  const { flow, status, attachments, actions } = frame;
  const body = flow;
  const copy = document.createElement('button');
  copy.type = 'button'; copy.className = 'message-copy'; copy.textContent = '复制'; copy.setAttribute('aria-label','复制这条回答');
  if (role === 'assistant') actions.append(copy);
  function renderProcess() {
    const folded = !expandedTurnProcesses.has(key);
    article.classList.toggle('turn-process-folded', folded);
    const failed = flow.querySelector('.tool-log.failed');
    const waiting = flow.querySelector('.tool-approval-button:not(:disabled)');
    const running = flow.querySelector('.tool-log.running');
    const background = flow.querySelector('.tool-log[data-status="background"]');
    frame.update({expanded: !folded, processLabel: folded
      ? waiting ? '过程 · 等待授权' : running ? '过程 · 工具正在运行' : failed ? '过程 · 有操作未完成' : background ? '过程 · 有后台作业' : '查看过程'
      : '收起过程'});
  }
  const segments = new Map();
  result = { node: article, flow, body: flow, status, attachments, tools: new Map(), text: '',
    setDetails: patch => frame.update(patch),
    destroy() { for (const tool of this.tools.values()) tool.destroy(); frame.destroy(); },
    startedAt: Date.now(), currentTool: '',
    begin(text, images, context) {
      this.flowItems = [];
      this.pendingTools = new Map();
      this.segmentKeys = new Set();
      this.text = role === 'user' ? text : '';
      this.currentTool = '';
      const folded = !expandedTurnProcesses.has(key);
      const proactive = context?.origin === 'proactive', interrupted = context?.interrupted === true;
      article.className = [`message ${role}`, folded && 'turn-process-folded', proactive && 'message-proactive', interrupted && 'message-interrupted'].filter(Boolean).join(' ');
      if (context?.messageID) article.dataset.sourceMessageId = context.messageID;
      else delete article.dataset.sourceMessageId;
      frame.update({label: roleName() + (proactive ? ' · 主动关心' : '') + (interrupted ? ' · 已停止' : ''),
        onCare: proactive ? () => void lifeUI.openCareMessage(context.session, context.messageIndex) : undefined});
      status.textContent = '';
      const imageKey = JSON.stringify(images);
      if (this.imageKey !== imageKey) { this.imageKey = imageKey; chatInput.renderImages(attachments, images); }
      if (role === 'user' && (this.renderedText !== text || this.receiptMode !== context?.qq)) {
        this.renderedText = text;
        this.receiptMode = context?.qq;
        renderUserContent(body, text, context?.qq);
      }
    },
    appendSegment(value,source) {
      this.text=[this.text,value].filter(Boolean).join('\n\n');
      copy.disabled=!this.text;
      const id = source.messageID || String(source.messageIndex);
      const revision = JSON.stringify([value, source, state.replyRhythm]);
      this.segmentKeys.add(id);
      const previous = segments.get(id);
      if (previous?.revision === revision) {
        this.flowItems.push(...previous.nodes);
        return;
      }
      // Pending output is ordinary Markdown until a structured component is
      // recognizable. Keep completed blocks mounted during token polls.
      if (source.messageIndex < 0 && !/(?:`{3,}|~{3,})[ \t]*chat-ui/i.test(value)) {
        const bubble = previous?.stream || document.createElement('div');
        bubble.className = 'reply-bubble';
        const node = bubble.firstChild || document.createElement('div');
        node.className = 'rich-text-segment';
        if (!node.parentNode) bubble.append(node);
        richText.renderStream(node, value);
        segments.set(id, {revision, nodes:[bubble], stream:bubble});
        this.flowItems.push(bubble);
        return;
      }
      const budget=richText.createBudget();
      let cached=null, ordinal=0;
      if(source.messageIndex>=0){
        const cacheKey=JSON.stringify([source.role,source.session,source.messageID || source.messageIndex]);
        cached=richMessages.get(cacheKey);
        if(!cached || cached.raw!==value || cached.segmented!==source.segmented){cached={raw:value,index:source.messageIndex,segmented:source.segmented,pieces:[]};richMessages.set(cacheKey,cached);}
        while(richMessages.size>96){
          const free=[...richMessages].find(([k,c])=>k!==cacheKey && !c.pieces.some(p=>p.node.contains(document.activeElement)));
          if(!free)break;richMessages.delete(free[0]);
        }
      }
      const renderPart = part => {
        const slot=ordinal++, old=cached?.pieces[slot];
        if(old){budget.count+=old.count;budget.bytes+=old.bytes;return old.node;}
        const node=document.createElement('div');node.className='rich-text-segment';
        const before={...budget};node.append(richText.render(part,{budget}));
        if(cached)cached.pieces[slot]={node,count:budget.count-before.count,bytes:budget.bytes-before.bytes};
        return node;
      };
      const pieces = source.segmented && state.replyRhythm !== 'single' ? splitReply(value) : [value];
      const nodes = pieces.map(piece => {
        const bubble = document.createElement('div'); bubble.className = pieces.length > 1 ? 'reply-bubble reply-conversational' : 'reply-bubble';
        bubble.append(interactiveUI.renderMessage(piece,source,renderPart));
        return bubble;
      });
      segments.set(id, {revision, nodes});
      this.flowItems.push(...nodes);
    },
    finish() {
      if (role !== 'assistant') return;
      for (const id of segments.keys()) if (!this.segmentKeys.has(id)) segments.delete(id);
      for (const [id, tool] of this.tools) if (!this.pendingTools.has(id)) { tool.destroy(); this.tools.delete(id); }
      const nodes = this.flowItems.flatMap(item => {
        if (typeof item !== 'string') return [item];
        const call = this.pendingTools.get(item);
        const node = toolLog(this, call.data, call.pending);
        const approval = this.tools.get(item)?.approval;
        return approval ? [node, approval] : [node];
      });
      this.sources = collectSources([...this.pendingTools.values()].map(call => call.data));
      frame.update({sourceCount: this.sources.length, onSources: () => openWebSources(this, this.node.querySelector('.turn-sources'))});
      reconcileChildren(flow, nodes);
      renderProcess?.();
      copy.disabled = !this.text;
      if (article.classList.contains('pending')) status.textContent = stepLabel(this);
    }
  };
  copy.addEventListener('click',()=>copyText(result.text,copy));
  historyCards.set(article, result);
  return result;
}

function openWebSources(message, trigger, selected = 0) {
  const entries = message.sources || [];
  if (!entries.length) return;
  return openSource({title: '网页来源', offset: selected, load: async index => {
    const item = entries[index];
    return {text: item.text || '工具记录没有包含该网页正文。可打开原网站查看。',
      location: `${index + 1} / ${entries.length} · ${item.title}\n${sourceLocation(item)}`,
      previous: index > 0 ? index - 1 : null, next: index + 1 < entries.length ? index + 1 : null,
      previousLabel: '上一来源', nextLabel: '下一来源', external: item.url};
  }}, trigger);
}
function openWebSource(url, trigger, message) {
  const safe = sourceURL(url);
  if (!safe) return;
  const entries = message?.sources || [];
  const selected = entries.findIndex(item => item.url === safe && item.kind === 'page');
  const index = selected < 0 ? entries.findIndex(item => item.url === safe) : selected;
  if (index >= 0) return openWebSources(message, trigger, index);
  return openSource({title: trigger.textContent || new URL(safe).hostname, load: async () => ({
    location: safe, text: '这条链接没有可核对的网页读取记录。打开原网站将离开当前应用视图。', external: safe
  })}, trigger);
}
ui.messages.addEventListener('click', event => {
  const anchor = event.target.closest('a[href]');
  if (!anchor || event.defaultPrevented || event.ctrlKey || event.metaKey || event.shiftKey || event.button !== 0 || !sourceURL(anchor.href)) return;
  if (!anchor.closest('.rich-text-segment')) return;
  event.preventDefault();
  openWebSource(anchor.href, anchor, historyCards.get(anchor.closest('.message')));
});

function renderUserContent(body,text,qq) {
  const marker = '\n\n[QQ 附件接收结果]\n';
  const start = qq ? text.lastIndexOf(marker) : -1;
  const receipts = start >= 0 ? parseReceipt(text.slice(start + marker.length)) : null;
  if (Array.isArray(receipts) && receipts.length && receipts.length <= 8 && receipts.every(item => typeof item?.name === 'string' && typeof item.status === 'string')) {
    body.textContent = text.slice(0,start);
    const details = document.createElement('details'); details.className = 'qq-receipts';
    const summary = document.createElement('summary'); summary.textContent = `QQ 附件 · ${receipts.length} 项`;
    details.append(summary);
    for (const receipt of receipts) {
      const label = document.createElement('p'); label.textContent = `${receipt.name} · ${receipt.status}`; details.append(label);
      if (typeof receipt.excerpt === 'string' && receipt.excerpt) {
        const excerpt = document.createElement('pre'); excerpt.textContent = receipt.excerpt; details.append(excerpt);
      }
    }
    body.append(details);
    return;
  }
  let response;
  try { response=JSON.parse(text)?.chat_ui_response; } catch {}
  if (response?.schema_version!==1 || !['quiz.single_choice','quiz.fill_blank'].includes(response.component_type)) {body.textContent=text;return;}
  const summary=document.createElement('p'); summary.className='ui-answer-summary';
  if (response.component_type==='quiz.single_choice' && typeof response.answer?.option_id==='string') summary.textContent=`互动答案 · 选择 ${response.answer.option_id}`;
  else if (Array.isArray(response.answer?.fields) && response.answer.fields.every(f=>typeof f.id==='string' && typeof f.value==='string')) summary.textContent=`互动答案 · ${response.answer.fields.map(f=>`${f.id}：${f.value}`).join(' / ')}`;
  else {body.textContent=text;return;}
  body.replaceChildren();
  const details=document.createElement('details'), label=document.createElement('summary'), source=document.createElement('pre');
  label.textContent='查看原始答案'; source.textContent=text; details.append(label,source); body.append(summary,details);
}

// A running turn keeps its elapsed time honest even when no new event arrives;
// a long step used to leave the status line frozen.
const liveMessages = new Set();
setInterval(() => {
  // The turn is rebuilt on every poll, so the start time lives on the session
  // rather than on any one card; otherwise elapsed time restarts at zero. Being
  // momentarily without a pending node is not the same as being idle: keep the
  // clock through streaming and queued states too.
  const busy = Boolean(document.querySelector('.message.pending')) || state.streaming || state.queuedCount;
  if (!busy) { state.turnStartedAt = 0; liveMessages.clear(); return; }
  if (!state.turnStartedAt) state.turnStartedAt = Date.now();
  for (const message of liveMessages) {
    if (!message.node.isConnected || !message.node.classList.contains('pending')) { liveMessages.delete(message); continue; }
    message.status.textContent = stepLabel(message);
  }
}, 1000);

function stepLabel(message) {
  // One turn can now run many steps, so "正在回复…" stopped being information. Show
  // which step, what is running, and how long the turn has been going.
  const steps = message.tools.size;
  const seconds = Math.max(0, Math.round((Date.now() - (state.turnStartedAt || message.startedAt)) / 1000));
  const elapsed = seconds >= 60 ? `${Math.floor(seconds / 60)}m${seconds % 60}s` : `${seconds}s`;
  const doing = message.currentTool ? `正在执行 ${message.currentTool}` : '等待模型回应';
  return steps ? `第 ${steps} 步 · ${doing} · 已用 ${elapsed}` : `${doing} · 已用 ${elapsed}`;
}

// A call is a process row in the flow, at the position it ran. Collecting them
// into one folded group before the answer erased that order: a turn that read a
// clock, then wrote two paragraphs, then searched, read as "three calls, some
// prose". Twenty calls now mean twenty 24px rows, which is what the turn did.
function queueHistoryTool(message, data, pending = false) {
  if (!message.pendingTools.has(data.id)) message.flowItems.push(data.id);
  message.pendingTools.set(data.id, {data, pending});
}

function toolLog(message, data, pending = false) {
  // The turn is alive as long as a tool is being added or resolved.
  if (pending) message.currentTool = data.name || '';
  let log = message.tools.get(data.id);
  if (!log) {
    const details = document.createElement('details'); details.className = 'tool-log';
    details.dataset.historyDetails = `tool:${data.id}`;
    const component = mountTool(details);
    log = { ...component, node: details,
      update(props) { this.props = props; component.update({...props, ...this.jobView}); },
      setJobView(patch) { this.jobView = {...this.jobView, ...patch}; component.update({...this.props, ...this.jobView}); },
      destroy() { this.disposeJob?.(); component.destroy(); }
    };
    message.tools.set(data.id, log);
  }
  const fingerprint = JSON.stringify([data, pending]);
  if (log.fingerprint === fingerprint) return log.node;
  log.fingerprint = fingerprint;
  const view = describeTool(data, pending);
  log.node.dataset.status = view.status;
  log.node.dataset.kind = data.view?.kind || 'other';
  log.node.dataset.card = data.view?.card || 'generic';
  log.node.classList.toggle('running', view.status === 'running');
  log.node.classList.toggle('failed', view.status === 'unfinished');
  const args = view.arguments || log.node.dataset.arguments || '';
  if (view.arguments) log.node.dataset.arguments = view.arguments;
  log.update({title: view.hint ? `${view.title} ${view.hint}` : view.title,
    state: view.status === 'completed' ? '' : view.statusLabel,
    context: [view.statusLabel, view.context].filter(Boolean).join(' · '),
    args, output: view.detail, hideOutput: view.empty});
  let currentProjection=data.view?.presentation || log.currentProjection;
  const placeProjection=next=>{const fingerprint=JSON.stringify(next);if(log.projectionFingerprint===fingerprint)return;log.projectionFingerprint=fingerprint;currentProjection=next;log.currentProjection=next;const rendered=renderPresentation(next,{host:log.node,onEffect:runEffect});log.presentation.replaceChildren(...(rendered?[rendered]:[]));};
  const runEffect=effect=>applyPresentationEffect(effect,{
    insertDraft:restoreDraft,toast:notice,refresh:()=>turnUI.refresh(),replace:placeProjection,
    patch:value=>{if(!currentProjection||!value?.root||!Number.isSafeInteger(value.revision)||value.revision<=Number(currentProjection.revision||0))throw new Error('界面更新版本已过期');placeProjection({...currentProjection,revision:value.revision,root:value.root});}
  }).catch(handleError);
  placeProjection(currentProjection);
  const resultFingerprint = JSON.stringify([data.name,data.output,data.view?.card,data.receipt]);
  if (log.resultFingerprint !== resultFingerprint) {
    log.resultFingerprint = resultFingerprint;
  log.results = searchResults(data, (url, trigger) => openWebSource(url, trigger, message)) || coursewareResult(data, (value, trigger) => openSource({title:value.document, load: async () => ({
    text:value.excerpt, location: ['调用时保存的课件原文', value.source_ref?.revision ? `修订 ${value.source_ref.revision}` : '',
      value.source_ref?.start_line ? `行 ${value.source_ref.start_line}–${value.source_ref.end_line}` : '', value.source_ref?.sha256].filter(Boolean).join(' · ')
  })}, trigger)) || workspaceDownload(data);
  log.resultsHost.replaceChildren(...[log.results, operationLookup(data)].filter(Boolean));
  }
  log.output.hidden = !log.imageJob && (view.empty || Boolean(log.results));
  // A call that only lacked an assessment can be authorized by the person who is
  // actually here. The ticket is host-issued for this exact argument digest and
  // can be spent once; the model cannot mint one.
  toolApproval(log, data.approval || (data.code === 'DECISION_NEEDS_APPROVAL' ? data.decision?.approval : null));
  // A drawing tool returns a JSON receipt, not a picture. Turn it into one so the
  // result is visible instead of being a wall of field names.
  if (view.status === 'completed') {
    const attach = result => attachGeneratedImage(message, result, (host, id) => chatInput.renderInlineImage(host, id));
    attach(data);
    const session = state.current;
    watchImageJob(log, data, (id, cancel) => {
      const path = '/api/sessions/' + encodeURIComponent(session) + '/image-jobs/' + encodeURIComponent(id);
      return cancel ? json(path + '/cancel', {method:'POST'}) : json(path);
    }, attach);
  }
  return log.node;
}

function parseReceipt(text) {
  try { return JSON.parse(text); } catch { return null; }
}

function operationLookup(data) {
  if (!['workspace_shell','web_script'].includes(data.name) || data.error) return null;
  const id = (parseReceipt(data.receipt) || parseReceipt(data.output))?.operation_id;
  if (typeof id !== 'string' || !/^[a-z0-9_-]{1,128}$/i.test(id)) return null;
  const session = state.current;
  const button = document.createElement('button');
  button.type = 'button'; button.className = 'text-button'; button.textContent = '查询原作业';
  button.addEventListener('click', () => {
    if (session !== state.current) return;
    void openSource({title:'原作业状态', load:async () => {
      const result = await json(`/api/sessions/${encodeURIComponent(session)}/operations/${encodeURIComponent(data.name)}/${encodeURIComponent(id)}`);
      const labels = {running:'运行中', succeeded:'已完成', completed:'已完成', failed:'失败', partial:'部分完成', canceled:'已取消', cancelled:'已取消', timed_out:'超时', cancel_requested:'已请求取消', outcome_unknown:'结果待核对', SANDBOX_UNAVAILABLE:'沙箱不可用'};
      const steps = result.budget;
      const status = labels[result.status] || result.status || '状态未返回';
      const location = [status, steps?.steps_limit ? `${steps.steps_used || 0} / ${steps.steps_limit} 步` : '', id].filter(Boolean).join(' · ');
      return {location, text: JSON.stringify(result, null, 2), reloadLabel:'刷新原状态'};
    }}, button);
  });
  return button;
}

function workspaceDownload(data) {
  const file=workspaceFileResult(data);
  if(!file)return null;
  const row=document.createElement('div');row.className='tool-download';
  const copy=document.createElement('span');copy.textContent=`${file.name} · ${Math.max(1,Math.ceil(file.bytes/1024))} KB`;
  const button = document.createElement('button');
  button.type = 'button';
  const label = '打开文件';
  button.textContent = label;
  button.addEventListener('click', () => openArtifact({ref:file.name, download:file.download_url}, button, button, label));
  row.append(copy,button);return row;
}

const approvalDialog = $('tool-approval-dialog');
const approvalSubmit = $('tool-approval-confirm');
const shownApprovals = new Set();
let dialogApproval = null;

function closeToolApproval() {
  dialogApproval = null;
  if (approvalDialog.open) approvalDialog.close();
}

function openToolApproval(entry) {
  if (entry.session !== state.current || !entry.node.isConnected || entry.approved) return;
  dialogApproval = entry;
  if (entry.request.id) shownApprovals.add(entry.request.id);
  $('tool-approval-name').textContent = entry.name;
  $('tool-approval-reason').textContent = entry.request.reason || '需要你确认这次操作。';
  const args = $('tool-approval-arguments');
  args.textContent = entry.arguments;
  args.hidden = !entry.arguments;
  $('tool-approval-error').textContent = '';
  approvalSubmit.disabled = entry.submitting;
  if (!approvalDialog.open) approvalDialog.showModal();
}

approvalDialog.addEventListener('close', () => {
  if (!approvalDialog.open) dialogApproval = null;
});
$('tool-approval-dismiss').addEventListener('click', closeToolApproval);
approvalSubmit.addEventListener('click', async () => {
  const entry = dialogApproval;
  if (!entry || entry.session !== state.current || !entry.node.isConnected || entry.submitting || entry.approved) return;
  const {tool, digest, id} = entry.request;
  entry.submitting = approvalSubmit.disabled = true;
  try {
    await json('/api/approvals', {method:'POST', body:JSON.stringify({session:entry.session, tool, digest, id})});
    entry.approved = true;
    entry.button.disabled = true;
    entry.button.textContent = '已授权';
    entry.hint.textContent = id ? '已确认，正在继续原操作。' : '发送一条消息以重试这条旧调用。';
    if (dialogApproval === entry) closeToolApproval();
  } catch (error) {
    if (dialogApproval === entry) $('tool-approval-error').textContent = error.message || '授权失败，请重试。';
  } finally {
    entry.submitting = false;
    if (dialogApproval === entry) approvalSubmit.disabled = false;
  }
});

function toolApproval(log, request) {
  const previous = log.approvalEntry;
  if (request && previous && previous.request.id === request.id && previous.request.digest === request.digest) return;
  if (previous === dialogApproval) closeToolApproval();
  log.approval?.remove();
  delete log.approval;
  delete log.approvalEntry;
  if (!request) return;
  const node = document.createElement('div'); node.className = 'tool-approval';
  const button = document.createElement('button'); button.type = 'button'; button.className = 'tool-approval-button';
  button.textContent = '查看授权请求';
  button.setAttribute('aria-haspopup', 'dialog');
  const hint = document.createElement('span'); hint.className = 'tool-approval-hint';
  hint.textContent = request.reason || '需要你确认这次操作。';
  const entry = {request, node, button, hint, session:state.current, name:log.heading.textContent, arguments:log.node.dataset.arguments || ''};
  node.append(button, hint);
  button.addEventListener('click', () => openToolApproval(entry));
  log.approval = node;
  log.approvalEntry = entry;
}

function syncToolApproval(cards) {
  if (dialogApproval && !dialogApproval.node.isConnected) closeToolApproval();
  if (approvalDialog.open || !state.streaming) return;
  for (const card of cards) for (const log of card.tools.values()) {
    const entry = log.approvalEntry;
    const id = entry?.request.id;
    if (id && !shownApprovals.has(id) && entry.node.isConnected) {
      openToolApproval(entry);
      return;
    }
  }
}

// Thinking is a process row inside the flow, collapsed to one line: the label
// plus the first line of the latest finished paragraph, opening in place. It used
// to sit above the whole turn as its own bordered block, which read as a section
// heading rather than as something the model did on the way to the answer.
function reasoningHeadline(text, running) {
  const strip = value => value.replaceAll('**', '').trim();
  const paragraphs = text.split(/\r?\n(?:[\t ]*\r?\n)+/);
  // While it streams, the newest paragraph's first line advances as the model
  // works, so the collapsed row reads as progress instead of a frozen label.
  for (let index = paragraphs.length - 1; index >= 0; index--) {
    const line = paragraphs[index].split('\n').find(value => value.trim());
    if (line) return strip(line);
  }
  return running ? '' : strip(text.split('\n')[0] || '');
}

function showReasoning(message, text, key, status = 'completed', atStart = false) {
  if (!text || !message) return;
  let view = reasoningViews.get(key);
  if (!view) {
    const node = document.createElement('details');
    node.className = 'reasoning-log'; node.dataset.historyDetails = key;
    view = {node, ...mountReasoning(node)};
    reasoningViews.set(key,view);
  }
  const running = status === 'running';
  const headline = reasoningHeadline(text, running);
  const label = running ? '正在思考' : status === 'completed' ? '思考' : '思考 · 未完成';
  const title = headline ? `${label} · ${headline}` : label;
  view.update({title, hint: headline || label, text});
  if (atStart) message.flowItems.unshift(view.node);
  else message.flowItems.push(view.node);
  while(reasoningViews.size>96) {
    const unused=[...reasoningViews].find(([k,v])=>k!==key && !v.node.isConnected);
    if (!unused) break; unused[1].destroy(); reasoningViews.delete(unused[0]);
  }
}

let renderedSession = null, touchingHistory = false, historyHoldUntil = 0, deferredHistory = null, historyTimer;

function flushHistoryAfterScroll() {
  clearTimeout(historyTimer);
  if (!deferredHistory || touchingHistory) return;
  historyTimer = setTimeout(() => {
    const history = deferredHistory;
    deferredHistory = null;
    if (history?.id === state.current) void applyTurnHistory(history);
  }, Math.max(0, historyHoldUntil - performance.now()) + 16);
}

function deferHistoryDuringScroll(history) {
  if (renderedSession !== history.id || (!touchingHistory && performance.now() >= historyHoldUntil)) return false;
  deferredHistory = history;
  flushHistoryAfterScroll();
  return true;
}

function historyDetailKey(node) {
  return JSON.stringify([node.closest('[data-message-id]')?.dataset.messageId, node.dataset.historyDetails]);
}

// Token counts are read at a glance, so they are compacted the way a person would
// write them: 517, 12.2K, 1.2M.
function compactTokens(value) {
  if (!Number.isFinite(value) || value <= 0) return '';
  if (value >= 1e6) return `${(value / 1e6).toFixed(1).replace(/\.0$/, '')}M`;
  if (value >= 1e3) return `${(value / 1e3).toFixed(1).replace(/\.0$/, '')}K`;
  return String(value);
}

// The prompt side is what the cache can apply to. Folding output in would make the
// share drop as a reply got longer, which says nothing about the cache.
function promptSideTokens(usage) {
  return (usage.input_tokens || 0) + (usage.cache_read_tokens || 0) + (usage.cache_write_tokens || 0);
}

function describeStats(stats) {
  const usage = stats?.usage || {};
  const parts = [];
  if (stats?.steps) parts.push(`${stats.steps} 步`);
  const billed = promptSideTokens(usage);
  const total = usage.total_tokens || billed + (usage.output_tokens || 0);
  if (total) parts.push(`${compactTokens(total)} token`);
  if (billed > 0) parts.push(`缓存命中 ${Math.round(((usage.cache_read_tokens || 0) / billed) * 100)}%`);
  // Throughput is output over the time actually spent generating: the wait before
  // the first token belongs to the model's thinking, not to writing.
  if (stats?.decode_ms > 0 && usage.output_tokens > 0) {
    const rate = usage.output_tokens / (stats.decode_ms / 1000);
    parts.push(`${rate >= 10 ? Math.round(rate) : rate.toFixed(1)} tok/s`);
  }
  return parts.join(' · ');
}

function describeStatsDetail(stats) {
  const usage = stats?.usage || {};
  const lines = [];
  const billed = promptSideTokens(usage);
  if (billed > 0) {
    lines.push(`未缓存输入 ${usage.input_tokens || 0}`);
    lines.push(`缓存读取 ${usage.cache_read_tokens || 0}`);
    if (usage.cache_write_tokens) lines.push(`缓存写入 ${usage.cache_write_tokens}`);
    lines.push(`缓存命中率 ${((usage.cache_read_tokens || 0) / billed * 100).toFixed(1)}%`);
  }
  lines.push(`输出 ${usage.output_tokens || 0}`);
  if (usage.reasoning_tokens) lines.push(`其中思考 ${usage.reasoning_tokens}`);
  if (stats?.ttft_ms && stats?.steps) lines.push(`首字平均 ${Math.round(stats.ttft_ms / stats.steps)} ms`);
  if (stats?.decode_ms) lines.push(`生成耗时 ${(stats.decode_ms / 1000).toFixed(1)} s`);
  return lines.join('\n');
}

// What the whole conversation has cost and how fast it runs, in the line under
// the composer. Every figure is summed from the turn store's own per-step
// measurements; the context share is the newest request's prompt side, which is
// what the next request starts from.
function summarizeDock(turns) {
  const totals = { turns: 0, steps: 0, decodeMs: 0, decodeTokens: 0, input: 0, cacheRead: 0, cacheWrite: 0, output: 0, reasoning: 0, latestPrompt: 0, latestWindow: 0, latestSequence: -Infinity };
  for (const turn of turns) {
    const stats = turn?.stats;
    if (!stats || !stats.steps) continue;
    const usage = stats.usage || {};
    totals.turns += 1;
    totals.steps += stats.steps;
    if (stats.decode_ms > 0 && (usage.output_tokens || 0) > 0) {
      totals.decodeMs += stats.decode_ms;
      totals.decodeTokens += usage.output_tokens;
    }
    totals.input += usage.input_tokens || 0;
    totals.cacheRead += usage.cache_read_tokens || 0;
    totals.cacheWrite += usage.cache_write_tokens || 0;
    totals.output += usage.output_tokens || 0;
    totals.reasoning += usage.reasoning_tokens || 0;
    const prompt = stats.latest_prompt_tokens || 0;
    const sequence = Number.isFinite(turn.sequence) ? turn.sequence : totals.turns;
    if (sequence >= totals.latestSequence) { totals.latestPrompt = prompt; totals.latestWindow = stats.context_window || 0; totals.latestSequence = sequence; }
  }
  return totals;
}

function dockRate(totals) {
  return totals.decodeMs > 0 ? totals.decodeTokens / (totals.decodeMs / 1000) : 0;
}

function dockSpeedText(totals) {
  const rate = dockRate(totals);
  if (!rate) return '';
  return `${rate >= 10 ? Math.round(rate) : rate.toFixed(1)} tok/s`;
}

// A ring is only drawn when the provider's capacity is known: a percentage
// against a guessed window would look like the same kind of fact as the measured
// token counts next to it.
function contextReading(totals) {
  const capacity = totals.latestWindow;
  if (!totals.latestPrompt) return null;
  if (!capacity) return { text: `上下文 ${compactTokens(totals.latestPrompt)}`, detail: `最近一次请求的上下文约 ${totals.latestPrompt} token。服务器没有提供这个模型的上限，因此不显示百分比。`, percent: null };
  const percent = Math.min(100, Math.round((totals.latestPrompt / capacity) * 100));
  return {
    text: `上下文 ${percent}%`,
    detail: `最近一次请求约 ${totals.latestPrompt} token，模型上限 ${capacity} token，已用 ${percent}%。`,
    percent,
  };
}

let dockTotals, dockSession;

function renderDockDetails(totals) {
  const billed = totals.input + totals.cacheRead + totals.cacheWrite;
  const rows = [
    ['累计轮次 / 模型调用', `${totals.turns} / ${totals.steps}`],
    ['未缓存输入', totals.input],
    ['缓存读取', totals.cacheRead],
    ['缓存写入', totals.cacheWrite],
    ...(billed ? [['提示缓存命中率', `${(totals.cacheRead / billed * 100).toFixed(1)}%`]] : []),
    ['输出 token', totals.output],
    ...(totals.reasoning ? [['其中思考 token', totals.reasoning]] : []),
    ...(totals.decodeMs ? [['实际生成累计耗时', `${(totals.decodeMs / 1000).toFixed(1)} 秒`], ['生成速度', dockSpeedText(totals)]] : []),
    ...(totals.latestPrompt ? [['最近一次上下文', `${totals.latestPrompt.toLocaleString()} token`]] : []),
    ...(totals.latestPrompt && totals.latestWindow ? [['该模型上下文上限', `${totals.latestWindow.toLocaleString()} token`]] : []),
  ];
  const detail = $('dock-detail-values');
  detail.replaceChildren(...rows.flatMap(([label, value]) => {
    const term = document.createElement('dt'), entry = document.createElement('dd');
    term.textContent = label;
    entry.textContent = value.toLocaleString();
    return [term, entry];
  }));
}

for (const id of ['dock-activity']) {
  $(id).addEventListener('click', () => {
    const dialog = $('dock-details');
    if (dockTotals && dockSession === state.current && !dialog.open) {
      renderDockDetails(dockTotals);
      dialog.showModal();
    }
  });
}

function updateDock(turns) {
  const dock = $('composer-dock');
  if (!dock) return;
  const totals = summarizeDock(turns);
  const dialog = $('dock-details');
  if (dialog.open && dockSession !== state.current) dialog.close();
  dockTotals = totals;
  dockSession = state.current;
  if (dialog.open) renderDockDetails(totals);
  const activity = $('dock-activity');
  const reading = contextReading(totals);
  const hasUsage = totals.input + totals.cacheRead + totals.cacheWrite + totals.output > 0;
  activity.textContent = reading ? `${reading.text} · 用量详情` : '对话用量';
  activity.title = reading?.detail || '查看 token、缓存与生成速度';
  activity.hidden = !hasUsage && !reading && !totals.steps;
  dock.hidden = activity.hidden;
}

// Artifact bytes are behind the API's authentication. Fetching through the same
// transport the rest of the page uses keeps the token off the URL bar and lets a
// stale session renew itself instead of failing with a bare 401.
async function fetchBytes(path) {
  const response = await request(path);
  if (!response.ok) throw new Error(response.status === 404 ? '文件已不存在' : `读取失败 (${response.status})`);
  return response.blob();
}

function artifactName(artifact) {
  return String(artifact.ref || '').split(/[\\/]/).filter(Boolean).pop() || '未命名成果';
}

let artifactViewEpoch = 0;
let artifactViewURL = '';
let detailReturn = null;
function showDetail(trigger) {
  if (!artifactDialog.open) {
    detailReturn = {trigger, session: state.current, anchor: captureReadingAnchor(), follow: state.follow};
    state.follow = false;
    artifactDialog.showModal();
  }
}
const artifactDialog = $('artifact-viewer');
function releaseArtifactView() {
  artifactViewEpoch++;
  if (artifactViewURL) URL.revokeObjectURL(artifactViewURL);
  artifactViewURL = '';
  $('artifact-preview').replaceChildren();
  $('artifact-navigation').replaceChildren();
  $('artifact-save').removeAttribute('href');
  $('artifact-save').hidden = true;
}
artifactDialog.addEventListener('close', () => {
  // A queued close event can arrive after a different document has opened.
  if (!artifactDialog.open) {
    releaseArtifactView();
    const saved = detailReturn; detailReturn = null;
    if (saved?.session === state.current) {
      restoreReadingAnchor(saved.anchor);
      if (saved.trigger?.isConnected) saved.trigger.focus({preventScroll:true});
      state.follow = saved.follow && ui.conversation.scrollHeight - ui.conversation.scrollTop - ui.conversation.clientHeight < 48;
      updateLatest(!state.follow);
    }
  }
});

// Shared, read-only detail surface. Keep the underlying list and chat mounted.
async function openSource({title, load, offset = 0}, trigger) {
  releaseArtifactView();
  const epoch = artifactViewEpoch;
  $('artifact-title').textContent = title;
  $('artifact-title').title = title;
  showDetail(trigger);
  async function page(next) {
    const body = $('artifact-preview'), nav = $('artifact-navigation');
    body.textContent = '正在读取…';
    nav.replaceChildren();
    try {
      const data = await load(next);
      if (epoch !== artifactViewEpoch || !artifactDialog.open) return;
      const meta = document.createElement('p');
      meta.className = 'life-meta';
      meta.textContent = data.location;
      const pre = document.createElement('pre');
      pre.textContent = data.text;
      body.replaceChildren(meta, pre);
      body.scrollTop = 0;
      if (sourceURL(data.external)) {
        const link = document.createElement('a'); link.className = 'text-button';
        link.href = sourceURL(data.external); link.target = '_blank'; link.rel = 'noopener noreferrer'; link.textContent = '打开原网站'; nav.append(link);
      }
      if (data.reloadLabel) {
        const reload = document.createElement('button');
        reload.type = 'button'; reload.className = 'text-button'; reload.textContent = data.reloadLabel;
        reload.addEventListener('click', () => void page(next)); nav.append(reload);
      }
      if (data.export) {
        const button = document.createElement('button');
        button.type = 'button'; button.className = 'text-button'; button.textContent = '导出引用';
        button.addEventListener('click', async () => {
          button.disabled = true;
          try { await data.export(); } catch (error) { button.textContent = error?.message || '导出失败，重试'; }
          finally { button.disabled = false; }
        });
        nav.append(button);
      }
      for (const [label, target] of [[data.previousLabel || '上一段', data.previous], [data.nextLabel || '下一段', data.next]]) {
        if (data.previous === undefined && data.next === undefined) break;
        const button = document.createElement('button');
        button.type = 'button'; button.className = 'text-button'; button.textContent = label;
        button.disabled = target == null;
        button.addEventListener('click', () => void page(target));
        nav.append(button);
      }
    } catch (error) {
      if (epoch !== artifactViewEpoch || !artifactDialog.open) return;
      body.textContent = error?.message || '读取失败';
      const retry = document.createElement('button');
      retry.type = 'button'; retry.className = 'text-button'; retry.textContent = '重试';
      retry.addEventListener('click', () => void page(next)); nav.append(retry);
    }
  }
  await page(offset);
}

async function openArtifact(artifact, trigger, action, label) {
  releaseArtifactView();
  const epoch = artifactViewEpoch;
  $('artifact-title').textContent = artifactName(artifact);
  $('artifact-title').title = artifactName(artifact);
  const body = $('artifact-preview');
  body.textContent = '正在读取…';
  showDetail(trigger);
  trigger.disabled = true;
  action.textContent = '正在获取…';
  try {
    const blob = await fetchBytes(artifact.download);
    if (epoch !== artifactViewEpoch || !artifactDialog.open) return;
    artifactViewURL = URL.createObjectURL(blob);
    const save = $('artifact-save');
    save.href = artifactViewURL;
    save.download = artifactName(artifact);
    save.hidden = false;
    body.replaceChildren();
    if (/^image\/(png|jpeg|gif|webp)$/.test(blob.type)) {
      const img = document.createElement('img');
      img.src = artifactViewURL;
      img.alt = artifactName(artifact);
      body.append(img);
    } else if ((/^text\//.test(blob.type) || /\.(txt|md|csv|json|log)$/i.test(artifactName(artifact))) && blob.size <= 1024 * 1024) {
      const text = await blob.text();
      if (epoch !== artifactViewEpoch || !artifactDialog.open) return;
      const pre = document.createElement('pre');
      pre.textContent = text;
      body.append(pre);
    } else {
      body.textContent = '文件已准备好。下载后可使用对应应用打开。';
    }
    action.textContent = label;
    action.removeAttribute('title');
  } catch (error) {
    if (epoch !== artifactViewEpoch) return;
    body.textContent = error?.message || '读取失败，请关闭后重试。';
    action.textContent = '重试';
    action.title = body.textContent;
  } finally {
    trigger.disabled = false;
    if (action.textContent === '正在获取…') action.textContent = label;
  }
}

function captureReadingAnchor() {
  return readingPosition.capture();
}
function restoreReadingAnchor(anchor) {
  readingPosition.restore(anchor);
}
const readingPosition = createReadingPosition({
  container: ui.conversation, messages: ui.messages, scope: () => state.current,
  following: () => state.follow,
  suspended: () => artifactDialog.open || touchingHistory || performance.now() < historyHoldUntil || hasReadingSelection(),
  followBottom: () => scrollBottom(),
});
function hasReadingSelection() {
  const selection = window.getSelection();
  return selection && !selection.isCollapsed && ui.conversation.contains(selection.anchorNode);
}

function renderHistory(messages, turns = [], hashes = new Map()) {
  chatInput.beforeHistoryRender();
  const focus=interactiveUI.captureFocus();
  const richFocus=document.activeElement?.closest?.('.rich-text-segment') ? document.activeElement : null;
  const sameSession = renderedSession === state.current;
  const readingAnchor = sameSession && (!state.follow || artifactDialog.open) ? captureReadingAnchor() : null;
  const details = new Map();
  if (sameSession) for (const node of ui.messages.querySelectorAll('[data-history-details]')) {
    const scroll = node.querySelector('.reasoning-body, .tool-output');
    details.set(historyDetailKey(node), {open: node.open, top: scroll?.scrollTop || 0, left: scroll?.scrollLeft || 0});
  }
  const previousCards = new Map();
  if (sameSession) for (const node of ui.messages.children) {
    const view = historyCards.get(node);
    if (!view) continue;
    const key = node.dataset.messageId;
    if (!previousCards.has(key)) previousCards.set(key, []);
    previousCards.get(key).push(view);
  }
  const nextCards = [];
  const makeCard = (role, text, key, images = [], context = null) => {
    const view = previousCards.get(key)?.shift() || card(role, key);
    view.begin(text, images, context);
    nextCards.push(view);
    return view;
  };
  ui.welcome.hidden = messages.length > 0;
  const relevant = turns.filter(t => t.content || t.text || t.reasoning_content || t.error || t.images?.length);
  const roots = relevant.filter(t => t.batch_id === t.id && t.status !== 'withdrawn');
  const members = new Map();
  for (const t of relevant) if (t.batch_id) { if (!members.has(t.batch_id)) members.set(t.batch_id,[]); members.get(t.batch_id).push(t); }
  for (const batch of members.values()) batch.sort((a,b) => a.sequence - b.sequence);
  const userKeys = new Map(), userOrigins = new Map(), userReceipts = new Map();
  const qqOrigin = item => item?.origin?.kind === 'channel' && /^(qq|onebot|aiocqhttp)/.test(item.origin.platform || '');
  for (const root of roots) {
    const bound = root.status === 'running' ? messages.length : root.end_index;
    const batch = members.get(root.id) || [];
    for (const [offset,t] of batch.entries()) {
      const index = root.start_index + offset;
      if (index >= bound) continue;
      userKeys.set(index, `${state.current}:user:${t.id}`);
      userOrigins.set(index, t);
      const label = t.origin?.kind === 'channel' ? (qqOrigin(t) ? '来自 QQ' : '来自外部消息') : '';
      const receipt = batch.length > 1 && offset === batch.length - 1 ? `${batch.length} 条连发已合并` : '';
      userReceipts.set(index,[label,receipt].filter(Boolean).join(' · '));
    }
  }
  const owner = index => [...turns].reverse().find(root => root.batch_id===root.id && index >= root.start_index && (root.status === 'running' || index < root.end_index));
  let current = null, currentStart = -1;
  const calls = new Map(), inserted = new Set(), reasoningSteps = new Map();
  const reasoningKey = (root, index) => `${state.current}:reasoning:${root.id}:${index}`;
  let legacyUser = 0;
  const incomplete = root => {
    if (inserted.has(root.id)) return; inserted.add(root.id);
    const end = root.status === 'running' ? messages.length : root.end_index;
    for (const [offset,t] of (members.get(root.id) || []).entries()) {
      if (root.start_index + offset >= end) { const user = makeCard('user',t.content,`${state.current}:user:${t.id}`,t.images || [],{qq:qqOrigin(t)}); user.status.textContent = root.status === 'running' ? '已接收':'这次未完成'; }
    }
    const committed = messages.slice(root.start_index,end).filter(m => m.role === 'assistant').map(m => m.content || '').join('');
    const remainder = root.text?.startsWith(committed) ? root.text.slice(committed.length) : root.text || '';
    if (root.status === 'running' && !remainder && committed && messages.slice(root.start_index,end).some(m => m.role === 'assistant' && !m.tool_calls?.length && m.content)) return;
    if (!current || currentStart < root.start_index) { current = makeCard('assistant','',`${state.current}:turn:${root.id}`); currentStart = end; }
    const steps = reasoningSteps.get(root.id) || [];
    const delivered = steps.filter(Boolean).join('\n\n');
    const combined = root.reasoning_content || '';
    const pending = delivered === '' ? combined : combined.startsWith(delivered + '\n\n') ? combined.slice(delivered.length + 2) : '';
    if (pending) showReasoning(current, pending, reasoningKey(root, steps.length), root.status);
    if (remainder) current.appendSegment(remainder,{role:state.roleID,session:state.current,messageIndex:-1,sha256:'',eligible:false,floor:uiFloor});
    for (const tool of root.tools || []) if (!calls.has(`${root.id}:${tool.id}`)) {
      const active = root.status === 'running';
      const event = !active && tool.status === 'running' ? {...tool,status:'unfinished'} : tool;
      queueHistoryTool(current,event,active && !tool.output && !tool.error);
      calls.set(`${root.id}:${tool.id}`,{card:current,name:tool.name});
    }
    current.node.classList.add(root.status === 'running' ? 'pending':'unfinished');
    current.status.textContent = root.status === 'running' ? stepLabel(current)
      : root.status === 'canceled' || root.status === 'interrupted' ? '已停止'
      : root.error || '回复未完成';
    current = null; currentStart = -1;
  };
  for (let index=0;index<messages.length;index++) {
    for (const root of roots) if (['failed','canceled','interrupted'].includes(root.status) && root.end_index === index) incomplete(root);
    const message = messages[index], root = owner(index), stableKey=message.id || String(index), key = root ? `${state.current}:turn:${root.id}`:`${state.current}:message:${stableKey}`;
    if (message.role === 'user') { legacyUser = index; const user=makeCard('user',message.content,userKeys.get(index) || `${state.current}:message:${stableKey}`,message.images || [],{qq:qqOrigin(userOrigins.get(index))}); user.status.textContent=userReceipts.get(index) || ''; if(message.id)user.node.dataset.sourceMessageId=message.id; current = null; currentStart = -1; }
    else if (message.role === 'assistant') {
      const final = !message.tool_calls?.length && (!root || root.status === 'completed' && index === root.end_index - 1);
      const source={role:state.roleID,session:state.current,messageID:message.id || '',messageIndex:index,sha256:hashes.get(index) || '',eligible:Boolean(hashes.get(index) && root && final),floor:uiFloor,segmented:final,origin:message.origin || '',interrupted:message.interrupted === true};
      if (!current) { current = makeCard('assistant','',key,[],source); currentStart = index; }
      let thoughtKey = `${state.current}:reasoning:${stableKey}`;
      if (root) {
        if (!reasoningSteps.has(root.id)) reasoningSteps.set(root.id, []);
        const steps = reasoningSteps.get(root.id);
        thoughtKey = reasoningKey(root, steps.length);
        steps.push(message.reasoning_content || '');
      }
      showReasoning(current, message.reasoning_content, thoughtKey, message.interrupted ? 'interrupted' : 'completed');
      if (message.content) current.appendSegment(message.content,source);
      for (const call of message.tool_calls || []) { queueHistoryTool(current,{id:call.id,name:call.function.name},true); calls.set(`${root?.id || `legacy-${legacyUser}`}:${call.id}`,{card:current,name:call.function.name}); }
      if (!message.tool_calls?.length) {
        if (!root || root.status === 'completed') {
          if (!current.node.querySelector('.voice-read')) voiceUI.attach(current);
          const voice=current.node.querySelector('.voice-read');
          if(voice)current.node.querySelector('.turn-action-slot')?.append(voice);
        }
        current = null; currentStart = -1;
      }
    } else if (message.role === 'tool') {
      const call = calls.get(`${root?.id || `legacy-${legacyUser}`}:${message.tool_call_id}`);
      if (call) {
        const event = root?.tools?.find(tool => tool.id === message.tool_call_id);
        queueHistoryTool(call.card,event?.view ? {...event, receipt: ['workspace_shell','web_script'].includes(event.name) ? message.content : undefined} : {id:message.tool_call_id,name:call.name,output:message.content,error:message.content.startsWith('Error: ') ? message.content.slice(7):''});
      }
    }
  }
  for (const root of roots) if (root.status === 'running' || ['failed','canceled','interrupted'].includes(root.status) && root.end_index >= messages.length) incomplete(root);
  for (const root of roots) if (root.status === 'completed' && !reasoningSteps.get(root.id)?.some(Boolean)) {
    showReasoning(nextCards.find(view => view.node.dataset.messageId === `${state.current}:turn:${root.id}`),
      root.reasoning_content, reasoningKey(root, 0), root.status, true);
  }
  for (const t of relevant.filter(t => t.status === 'queued').sort((a,b) => a.sequence - b.sequence)) {
    const pending = makeCard('user',t.content,`${state.current}:user:${t.id}`,t.images || [],{qq:qqOrigin(t)}); pending.node.classList.add('queued'); pending.status.textContent = '待发送';
  }
  liveMessages.clear();
  for (const view of nextCards) {
    view.finish();
    if (view.node.classList.contains('pending')) liveMessages.add(view);
  }
  const retained = new Set(nextCards.map(view => view.node));
  for (const node of ui.messages.children) if (!retained.has(node)) historyCards.get(node)?.destroy();
  reconcileChildren(ui.messages, nextCards.map(view => view.node));
  syncToolApproval(nextCards);
  renderedSession = state.current;
  // A completed turn can still carry a note: the reply reads as a finished job,
  // but an operation behind it failed. Show it instead of letting silence look
  // like success.
  for (const root of roots) {
    if (root.status !== 'completed' || !root.error) continue;
    const note = ui.messages.querySelector(`[data-message-id="${CSS.escape(`${state.current}:turn:${root.id}`)}"] .message-status`);
    if (note) note.textContent = root.error;
  }
  // Results the task produced are appended below, from the server's projection
  // rather than inferred from the reply text.
  renderTurnArtifacts(turns);
  for (const turn of roots) {
    const id = CSS.escape(`${state.current}:turn:${turn.id}`);
    const actions = ui.messages.querySelector(`[data-message-id="${id}"] .message-actions`);
    const summary = turn.stats?.steps ? describeStats(turn.stats) : '';
    if (!actions) continue;
    const model = turn.model && turn.model + ({medium:' · 思考 中',high:' · 思考 高',ultra:' · 思考 超高'}[turn.thinking] || '');
    const view = historyCards.get(actions.closest('.message'));
    view?.setDetails({info: [model, summary].filter(Boolean).join('\n'), infoTitle: summary ? describeStatsDetail(turn.stats) : ''});
  }
  for (const node of ui.messages.querySelectorAll('[data-history-details]')) {
    const saved = details.get(historyDetailKey(node));
    const scroll = saved && node.querySelector('.reasoning-body, .tool-output');
    if (!saved) continue;
    if (node.open !== saved.open) node.open = saved.open;
    if (scroll?.scrollTop !== saved.top && scroll) scroll.scrollTop = saved.top;
    if (scroll?.scrollLeft !== saved.left && scroll) scroll.scrollLeft = saved.left;
  }
  updateDock(turns);
  workspace.reconcile();
  interactiveUI.reconcileResponses(answerTurns(turns),turnUI.pendingSnapshot().pending);
  interactiveUI.update(); interactiveUI.restoreFocus(focus);
  if(richFocus?.isConnected && document.activeElement===document.body)richFocus.focus({preventScroll:true});
  void refreshSurfaces(turns);
  // Only the newest completed turn can be purged: removing an older one would
  // leave later turns pointing at message indexes that no longer exist.
  const newest = [...roots].filter(t => t.status === 'completed').pop();
  const newestKey = newest?.end_index === messages.length ? `${state.current}:user:${newest.id}` : '';
  for (const button of ui.messages.querySelectorAll('.delete-turn')) {
    if (button.parentElement.dataset.messageId !== newestKey) button.remove();
  }
  if (newest && newest.end_index === messages.length) {
    const node = ui.messages.querySelector(`[data-message-id="${CSS.escape(newestKey)}"]`);
    if (node && !node.querySelector('.delete-turn')) {
      const remove = document.createElement('button');
      remove.className = 'delete-turn'; remove.type = 'button';
      remove.textContent = '删除这轮记录';
      remove.addEventListener('click', event => { event.stopPropagation(); purgeTurn(newest); });
      node.append(remove);
    }
  }
  if (!messages.length && !relevant.length) ui.conversation.scrollTop = 0;
  else if (readingAnchor) restoreReadingAnchor(readingAnchor);
  else if (state.follow) scrollBottom();
  readingPosition.remember();
  updateLatest(!state.follow);
  lastRenderedTurns = turns;
}

// Deliverables come from the server's task projection, not from the reply text.
// Kept off the render path on purpose: /tasks answering slower than one poll used
// to hold the transcript hostage, because each newer snapshot bumped
// historyRevision and the one waiting on /tasks was thrown away — the body stayed
// at its initial content while progress kept arriving.
let lastRenderedTurns = [];
function renderTurnArtifacts(turns = []) {
  if (!(state.contracts instanceof Map)) return;
  for (const root of turns) {
    if (!root || root.batch_id !== root.id || root.status === 'withdrawn') continue;
    const task = state.contracts.get(root.id);
    if (!task) continue;
    const artifacts = [];
    for (const run of task.runs || []) for (const operation of run.operations || []) for (const artifact of operation.artifacts || []) if (artifact.download) artifacts.push(artifact);
    if (!artifacts.length) continue;
    const card = ui.messages.querySelector(`[data-message-id="${CSS.escape(`${state.current}:turn:${root.id}`)}"]`);
    const host = card?.querySelector('.message-artifacts');
    if (!host) continue;
    const box = host.querySelector('.task-artifacts') || document.createElement('div');
    const fingerprint = JSON.stringify(artifacts);
    if (box.dataset.fingerprint === fingerprint) continue;
    box.className = 'task-artifacts';
    box.dataset.fingerprint = fingerprint;
    box.replaceChildren();
    for (const artifact of artifacts) {
      // A plain anchor would be fetched without the bearer token and come back
      // 401, so the bytes are pulled through the authenticated transport and handed
      // to the browser as a local object URL.
      const link = document.createElement('button');
      link.type = 'button';
      link.className = 'task-artifact';
      const label = '打开成果';
      const icon = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
      icon.setAttribute('viewBox', '0 0 24 24');
      icon.setAttribute('aria-hidden', 'true');
      const glyph = document.createElementNS(icon.namespaceURI, 'path');
      glyph.setAttribute('d', 'M6 3h8l4 4v14H6zM14 3v5h4M9 12h6m-6 4h6');
      icon.append(glyph);
      const name = document.createElement('span'), action = document.createElement('span');
      name.className = 'task-artifact-name';
      name.textContent = artifactName(artifact);
      action.className = 'task-artifact-action';
      action.textContent = label;
      action.setAttribute('aria-live', 'polite');
      link.append(icon, name, action);
      link.addEventListener('click', () => openArtifact(artifact, link, action, label));
      box.append(link);
    }
    // Deliverables sit in the turn tail, beside the cost line, the way DSH keeps
    // them at the end of the turn instead of inside whichever tool produced them.
    if (!box.isConnected) host.append(box);
  }
}

// Persistent surfaces are host-stored views bound to one conversation. They are
// fetched on every history render because the model may have created or replaced
// one during the turn, and they live outside the message list so a later turn
// cannot bury them. The epoch guard drops a response that arrives after the user
// already switched conversations.
let surfacesEpoch = 0;
let surfacesScope = '';
let studyReferences = new Map();

function indexStudyReferences(turns) {
  const references = new Map();
  for (const turn of turns) for (const tool of turn.tools || []) {
    if (tool.name !== 'study_surface_save' || tool.error || turn.status === 'withdrawn') continue;
    const result = parseReceipt(tool.output);
    const ref = result?.source_ref;
    if (result?.surface_id && Number.isSafeInteger(result.revision) && ref?.document_id && /^[a-f0-9]{64}$/.test(ref.sha256)) {
      references.set(`${result.surface_id}:${result.revision}`, ref);
    }
  }
  return references;
}

async function refreshSurfaces(turns) {
  const host = $('surface-stack');
  const session = state.current;
  const scope = `${authEpoch}:${session || ''}`;
  const epoch = ++surfacesEpoch;
  if (scope !== surfacesScope || !state.token) {
    surfacesScope = scope;
    studyReferences = new Map();
    host.replaceChildren();
    host.hidden = true;
  }
  if (!session || !state.token) return;
  if (turns) studyReferences = indexStudyReferences(turns);
  try {
    const data = await json(`/api/sessions/${encodeURIComponent(session)}/surfaces`);
    if (epoch !== surfacesEpoch || scope !== surfacesScope || state.current !== session) return;
    if (Array.isArray(data?.items)) renderSurfaceStack(host, data.items, session, state.roleID);
  } catch { /* Keep the last confirmed revision while connection recovers. */ }
}

function surfacePath(session, id) {
  return `/api/sessions/${encodeURIComponent(session)}/surfaces/${encodeURIComponent(id)}`;
}

async function assertSurfaceCurrent(session, item) {
  const epoch = authEpoch;
  const latest = await json(surfacePath(session,item.id));
  if (state.current !== session || epoch !== authEpoch) return false;
  if (latest.revision !== item.revision || latest.created_at !== item.created_at) {
    void refreshSurfaces();
    throw new Error('面板已更新，请使用最新版本。');
  }
  return true;
}

function openStudyReference(item, ref, session, role, trigger) {
  return openSource({title:item.view.title || '课件原文', load:async () => {
    if (!await assertSurfaceCurrent(session,item)) throw new Error('请返回原会话查看。');
    const size = Math.max(500, ref.end - ref.start);
    const path = `/api/courseware/${encodeURIComponent(ref.document_id)}/source?role_id=${encodeURIComponent(role)}&offset=${ref.start}&limit=${size}`;
    const data = await json(path);
    const source = data.source_ref;
    if (!source || source.document_id !== ref.document_id || source.revision !== ref.revision || source.sha256 !== ref.sha256 || source.start !== ref.start || source.end !== ref.end) {
      throw new Error('课件或引用范围已变化，无法展示该版本的原文。');
    }
    const page = source.start_page ? `幻灯片 ${source.start_page}–${source.end_page} · ` : '';
    return {text:data.excerpt, location:`${data.document.name} · ${page}原文行 ${source.start_line}–${source.end_line} · 修订 ${source.revision}`};
  }}, trigger);
}

function renderSurfaceStack(host, items, session, role) {
  const previous = new Map([...host.children].map(node => [node.dataset.surface,node]));
  const nodes = [];
  for (const item of items) {
    const view = item?.view;
    if (!view || !item.id || !Number.isSafeInteger(item.revision)) continue;
    const ref = studyReferences.get(`${item.id}:${item.revision}`);
    const key = JSON.stringify([item.created_at,item.revision,ref]);
    const existing = previous.get(item.id);
    if (existing?.dataset.renderKey === key) { nodes.push(existing); continue; }
    const card = document.createElement('article');
    card.className = 'surface-card';
    card.dataset.surface = item.id;
    card.dataset.renderKey = key;
    const rendered = renderPresentation(view, {onEffect: async effect => {
      try {
        if (card.isConnected && await assertSurfaceCurrent(session,item) && card.isConnected) await surfaceEffect(effect);
      } catch (error) { handleError(error); }
    }});
    if (!rendered) continue;
    const header = document.createElement('header');
    const label = document.createElement('span');
    label.className = 'surface-label';
    label.textContent = view.title || ({panel:'面板',strip:'提示',tool_card:'卡片'}[view.surface]) || '界面';
    const remove = document.createElement('button');
    remove.type = 'button'; remove.className = 'surface-remove'; remove.textContent = '移除';
    remove.addEventListener('click', async () => {
      if (session !== state.current) return;
      remove.disabled = true;
      try {
        await json(`${surfacePath(session,item.id)}?revision=${item.revision}`, {method:'DELETE'});
        if (session === state.current) await refreshSurfaces();
      } catch (error) {
        if (session === state.current) {
          handleError(error);
          if (error.status === 404 || error.status === 409) await refreshSurfaces();
        }
      } finally { remove.disabled = false; }
    });
    header.append(label,remove);
    card.append(header,rendered);
    if (ref) {
      const source = document.createElement('button');
      source.type = 'button'; source.className = 'surface-source text-button'; source.textContent = '查看课件依据';
      source.addEventListener('click', () => void openStudyReference(item,ref,session,role,source));
      card.append(source);
    }
    nodes.push(card);
  }
  if (nodes.length === host.children.length && nodes.every((node,index) => node === host.children[index])) return;
  const anchor = !state.follow && captureReadingAnchor();
  reconcileChildren(host,nodes);
  host.hidden = !nodes.length;
  if (anchor) restoreReadingAnchor(anchor);
  else scrollBottom();
}

function surfaceEffect(effect) {
  return applyPresentationEffect(effect, {
    insertDraft: restoreDraft,
    toast: notice,
    refresh: () => turnUI.refresh(),
  });
}

// Physically removes one turn: its messages leave the journal file, not just the view.
async function purgeTurn(turn) {
  if (!confirm('删除这一轮的对话记录？它会从服务器上的聊天记录中移除，无法撤销。')) return;
  await json(`/api/sessions/${encodeURIComponent(state.current)}/turns/${encodeURIComponent(turn.id)}?purge=1`, { method: 'DELETE' });
  await refreshSessions();
  await selectSession(state.current);
}
let unreadBelow = false;
function updateLatest(changed = false) {
  if (changed && !state.follow) unreadBelow = true;
  if (state.follow) unreadBelow = false;
  const button=$('scroll-latest');
  button.hidden=state.follow || !ui.messages.childElementCount;
  button.classList.toggle('has-new',unreadBelow);
  $('scroll-latest-label').textContent=unreadBelow?'查看新回复':'回到最新消息';
}
function scrollBottom(force = false) { if (!artifactDialog.open && (force || state.follow) && (force || !hasReadingSelection())) { ui.conversation.scrollTop = ui.conversation.scrollHeight; if(force)state.follow=true; updateLatest(); } }
async function applyTurnHistory(history) {
  if (!state.token || history.id !== state.current) return;
  const revision=++historyRevision, epoch=authEpoch, session=state.current;
  if (deferHistoryDuringScroll(history)) return;
  deferredHistory = null;
  if (state.roleID !== (history.role_id || 'companion')) { roleProposalsUI.clear(); topicsUI.clear(); state.memories = []; ui['memory-count'].hidden = true; }
  state.roleID = history.role_id || 'companion'; state.replyRhythm = history.reply_rhythm || 'default'; state.summary = history.summary; showSummary();
  chatInput.syncScope();
  interactiveUI.syncScope(state.roleID,state.current);
  uiFloor=history.ui_context_floor || 0;
  activitiesUI.context(history.activity || null);
  // Task state comes from the server's own projection, so the page does not
  // re-derive which operations failed or where they ran. It only feeds the
  // deliverables at the turn tail, so it must never gate the transcript.
  if (renderedSession !== state.current) state.contracts = new Map();
  void syncContracts(session);
  if (revision !== historyRevision || epoch !== authEpoch || session !== state.current) return;
  const hashes=new Map();
  try {
    await Promise.all((history.messages || []).map(async(message,index)=>{
      if(message.role!=='assistant' || !message.content?.includes('chat-ui') || !crypto.subtle) return;
      const hash=await crypto.subtle.digest('SHA-256',new TextEncoder().encode(message.content));
      hashes.set(index,Array.from(new Uint8Array(hash),b=>b.toString(16).padStart(2,'0')).join(''));
    }));
  } catch { notice('当前浏览器无法校验互动来源，组件保持只读。'); }
  if (revision!==historyRevision || epoch!==authEpoch || session!==state.current) return;
  if (deferHistoryDuringScroll(history)) return;
  uiSourceMessages=history.messages || [];
  for(const [key,entry] of richMessages)if(uiSourceMessages[entry.index]?.role!=='assistant' || uiSourceMessages[entry.index].content!==entry.raw)richMessages.delete(key);
  interactiveUI.retainSources([...hashes].map(([message_index,sha256])=>({message_index,sha256})));
  renderHistory(history.messages || [],history.turns || [],hashes);
}
// At most one /tasks read per session in flight. The transcript never waits for
// it; when the projection lands the deliverables are patched in place, and the
// fingerprint check makes a late answer a no-op instead of a rebuild.
const contractsInFlight = new Map();
function syncContracts(session) {
  if (!state.token || !session) return Promise.resolve();
  if (contractsInFlight.has(session)) return contractsInFlight.get(session);
  const promise = (async () => {
    let tasks;
    try { tasks = await json(`/api/sessions/${encodeURIComponent(session)}/tasks`); }
    catch { return; }
    if (!state.token || session !== state.current) return;
    state.contracts = new Map((Array.isArray(tasks) ? tasks : []).map(task => [task.id, task]));
    renderTurnArtifacts(lastRenderedTurns);
  })().finally(() => contractsInFlight.delete(session));
  contractsInFlight.set(session, promise);
  return promise;
}
async function refreshAfterTurn() {
  if (!state.token) return;
  await refreshSessions(); await refreshMemoryCount(); await taskUI.refresh(); await lifeUI.refresh(); await activitiesUI.refresh();
}
async function selectSession(id) {
  if (id !== state.current) closeToolApproval();
  if (artifactDialog.open) artifactDialog.close();
  releaseArtifactView();
  if (state.submitting || state.compacting || state.imageBusy) return;
  voiceUI.clear();
  if(id!==state.current)clearInteractiveUI();
  chatInput.discard(); state.follow=true;
  const selected = ++sessionSelection;
  turnUI.detach(); state.loading = true; updateUI(); notice();
  try {
    const history = await json(`/api/sessions/${encodeURIComponent(id)}/messages`);
    if (selected !== sessionSelection || !state.token) return;
    state.current = id; storage.set('chat-session',id); turnUI.watch(id,history);
    // Host tooling is granted per conversation, so the preset has to follow the
    // selection rather than keep the previous conversation's answer.
    void hostTools.refresh();
    renderSessions(); drawer(false);
    if (history.messages?.length || history.turns?.some(turn => turn.content || turn.text || turn.images?.length)) scrollBottom(true);
    else ui.conversation.scrollTop = 0;
    taskUI.refresh().catch(handleError); lifeUI.refresh().catch(handleError); activitiesUI.refresh().catch(handleError);
  } finally { if (selected === sessionSelection) { state.loading = false; updateUI(); } }
}
async function createRemoteSession() {
  const targetRole = 'companion', auth = state.token;
  const item = await json('/api/sessions',{method:'POST',body:JSON.stringify({role_id:targetRole})});
  if (state.token !== auth) throw new Error('连接已变化，请重新打开会话。');
  state.roleID = item.role_id || targetRole;
  state.current = item.id; state.external = false; state.summary = null; showSummary(); storage.set('chat-session',item.id);
  state.sessions.unshift(item); renderSessions(); return item;
}
async function newChat() {
  if (state.streaming || state.external || state.loading || state.compacting || state.submitting || state.submitUnknown || state.imageBusy) return;
  voiceUI.clear();
  clearInteractiveUI();
  chatInput.discard(); state.follow=true;
  const selected = ++sessionSelection;
  state.loading = true; turnUI.detach(); updateUI(); notice();
  try {
    const item = await createRemoteSession();
    if (selected !== sessionSelection || !state.token) return false;
    turnUI.watch(item.id,{id:item.id,messages:[],turns:[],active:false,role_id:state.roleID,queue_paused:false});
    drawer(false); ui.prompt.value = ''; ui.prompt.style.height = 'auto'; lifeUI.refresh().catch(handleError); return true;
  } catch (error) { handleError(error); return false; }
  finally { if (selected === sessionSelection) { state.loading = false; updateUI(); ui.prompt.focus(); } }
}

async function openActivityChat(activity) {
  if (!state.token || state.loading || state.streaming || state.external || state.compacting || state.submitting || state.submitUnknown || state.queuedCount) throw new Error('请先停止生成并处理当前队列，再开始活动聊天。');
  if (state.roleID !== 'companion') throw new Error('旧角色会话只保留查看；请先开始一个新的统一会话。');
  if (ui.prompt.value.trim() || chatInput.hasUnsentImages()) throw new Error('输入框里还有草稿，请先发送或清空，再开始活动聊天。');
  if (activity.role_id !== state.roleID || activity.status !== 'active') throw new Error('请在当前角色下恢复活动，再接着聊。');
  voiceUI.clear();
  clearInteractiveUI();
  const selected = ++sessionSelection, auth = state.token, role = state.roleID;
  state.loading = true; turnUI.detach(); updateUI(); notice();
  try {
    const item = await createRemoteSession();
    if (selected !== sessionSelection || state.token !== auth || state.roleID !== role) return;
    turnUI.watch(item.id,{id:item.id,messages:[],turns:[],active:false,role_id:role,queue_paused:false});
    await json(`/api/activities/${encodeURIComponent(activity.id)}/attach?role_id=${encodeURIComponent(role)}`,{method:'POST',body:JSON.stringify({revision:activity.revision,session_id:item.id})});
    if (selected !== sessionSelection || state.token !== auth || state.roleID !== role) return;
    await turnUI.refresh();
    const starters = {bedtime:'睡前陪我轻松聊一会儿吧。',reflection:'我们聊聊今天的一件小事吧。',interest:'我们接着聊这个感兴趣的话题吧。',small_step:'陪我看看这个小目标，现在能做怎样的一小步？'};
    ui.prompt.value = activity.progress ? '我们从上次保存的进展接着聊吧。' : starters[activity.kind] || '我们接着聊这个活动吧。';
    ui.prompt.style.height = 'auto'; drawer(false); notice('活动已关联。开场放在输入框里，点发送后才会调用模型。');
  } finally { if (selected === sessionSelection) { state.loading = false; updateUI(); ui.prompt.focus(); } }
}

function restoreDraft(text) {
  const existing = ui.prompt.value;
  ui.prompt.value = existing.trim() ? `${text}\n\n${existing}` : text;
  notice(existing.trim() ? '未提交的内容已放在输入框前面，可以编辑后再发送。' : '内容已放回输入框，可以编辑后再发送。'); ui.prompt.style.height = `${Math.min(ui.prompt.scrollHeight,160)}px`; updateUI(); ui.prompt.focus(); return true;
}
async function restoreTurnDraft(text,mode,options={}) {
  if(state.imageBusy)return false;
  try { await chatInput.restoreUploaded(options); restoreDraft(text); return true; }
  catch(error){ handleError(error); return false; }
}
async function sendMessage(event) {
  event?.preventDefault();
  const text = ui.prompt.value.trim();
  if ((!text && !chatInput.hasImages()) || !state.token || state.loading || state.compacting || state.submitting || state.submitUnknown || state.imageBusy) return;
  if (new TextEncoder().encode(text).length > 65536) { notice('消息过长，请缩短到 64 KiB 以内。'); return; }
  const supplement = event?.submitter?.id === 'supplement-send';
  if (supplement && (!state.streaming || !text || chatInput.hasImages())) return;
  voiceUI.stop();
  try {
    const options={...await chatInput.prepare(),supplement};
    if (ui.prompt.value.trim()===text) {ui.prompt.value='';ui.prompt.style.height='auto';}
    state.follow=true;notice();updateUI();
    await turnUI.submit(text,'auto',false,options);
  } catch(error){handleError(error);}
  updateUI();ui.prompt.focus();
}
async function stopMessage() { await turnUI.stop(); }

ui['login-form'].addEventListener('submit', event => { event.preventDefault(); if($('legacy-login-fields').hidden){deviceAuth.connect();return;} const token=ui['access-token'].value.trim();if(token)connect(token); });
ui.logout.addEventListener('click', logout);
ui['new-chat'].addEventListener('click', newChat);
$('session-filter').addEventListener('input',renderSessions);
ui.menu.addEventListener('click', () => drawer(!ui.sidebar.classList.contains('open')));
// DSH collapses the rail to a 56px icon column. The choice is a preference, so it
// lives in localStorage rather than the session-scoped store.
const railStored = () => { try { return localStorage.getItem('chat-rail') === '1'; } catch { return false; } };
function setRail(collapsed, remember = true) {
  document.body.classList.toggle('rail-collapsed', collapsed);
  if (!ui['rail-toggle']) return;
  ui['rail-toggle'].setAttribute('aria-expanded', String(!collapsed));
  ui['rail-toggle'].setAttribute('aria-label', collapsed ? '展开会话列表' : '收起会话列表');
  if (remember) { try { localStorage.setItem('chat-rail', collapsed ? '1' : '0'); } catch {} }
}
if (ui['rail-toggle']) {
  setRail(railStored(), false);
  ui['rail-toggle'].addEventListener('click', () => setRail(!document.body.classList.contains('rail-collapsed')));
}
ui['drawer-scrim'].addEventListener('click', () => drawer(false));
ui.composer.addEventListener('submit', sendMessage);
ui.stop.addEventListener('click', stopMessage);
ui.prompt.addEventListener('input', () => { ui.prompt.style.height = 'auto'; ui.prompt.style.height = `${Math.min(ui.prompt.scrollHeight, 160)}px`; updateUI(); });
ui.prompt.addEventListener('keydown', event => { if (event.key === 'Enter' && !event.shiftKey && !event.isComposing && !matchMedia('(pointer: coarse)').matches) { event.preventDefault(); sendMessage(); } });
function holdHistoryWhileReading() {
  historyHoldUntil = performance.now() + 220;
  flushHistoryAfterScroll();
}
ui.conversation.addEventListener('touchstart', () => { touchingHistory = true; }, { passive: true });
ui.conversation.addEventListener('touchmove', event => {
  if (event.target.closest?.('.reasoning-body,.tool-output')) state.follow = false;
  holdHistoryWhileReading();
}, { passive: true });
for (const type of ['touchend','touchcancel']) window.addEventListener(type, event => {
  if (touchingHistory && !event.touches.length) { touchingHistory = false; holdHistoryWhileReading(); }
}, { passive: true });
ui.conversation.addEventListener('wheel', event => {
  if (event.target.closest?.('.reasoning-body,.tool-output')) state.follow = false;
  holdHistoryWhileReading();
}, { passive: true });
ui.conversation.addEventListener('scroll', () => {
  if (artifactDialog.open) return;
  state.follow = !hasReadingSelection() && ui.conversation.scrollHeight - ui.conversation.scrollTop - ui.conversation.clientHeight < 100;
  if (touchingHistory || performance.now() < historyHoldUntil) holdHistoryWhileReading();
  updateLatest();
}, { passive: true });
ui.conversation.addEventListener('scroll', event => {
  if (event.target !== ui.conversation && (touchingHistory || performance.now() < historyHoldUntil)) holdHistoryWhileReading();
}, { capture: true, passive: true });
document.addEventListener('focusin',event=>{ if(event.target.closest?.('.chat-ui-card')) {state.follow=false;updateLatest();} });
document.addEventListener('selectionchange', () => {
  if (hasReadingSelection()) { state.follow=false; readingPosition.remember(); updateLatest(); }
});
$('scroll-latest').addEventListener('click',()=>scrollBottom(true));
document.querySelectorAll('[data-prompt]').forEach(button => button.addEventListener('click', () => { if (!state.streaming && !state.external && !state.loading) { ui.prompt.value = button.dataset.prompt; sendMessage(); } }));
document.addEventListener('keydown', event => { if (event.key === 'Escape') drawer(false); if (event.key.toLowerCase() === 'n' && !event.ctrlKey && !event.metaKey && !event.altKey && !['INPUT', 'TEXTAREA', 'BUTTON'].includes(document.activeElement.tagName) && ui['login-overlay'].hidden && !document.querySelector('dialog[open]')) newChat(); });
ui['delete-session'].addEventListener('click', () => {
  const current = state.sessions.find(item => item.id === state.current);
  if (!current) return;
  deleteSession(current).catch(handleError);
});
ui['reset-chat'].addEventListener('click', async () => {
  if (!state.current || !confirm('重置会清空当前对话上下文，原始聊天记录和本角色长期记忆仍保留。是否继续？')) return;
  voiceUI.clear();
  clearInteractiveUI();
  try { await json(`/api/sessions/${state.current}/reset`, { method: 'POST' }); await refreshSessions(); await selectSession(state.current); }
  catch (error) { handleError(error); }
});
ui.settings.addEventListener('click', () => {
  drawer(false);
  if (!state.config) return;
  const modelSection=$('model-configs');
  if(modelSection){modelSection.querySelector('h3').textContent=state.config.desktop_local?'本机模型':'服务器模型';modelSection.querySelector(':scope > p').textContent=state.config.desktop_local?'API Key 只保存在这台电脑的本地数据目录；配置更新只影响之后发起的请求。':'按 DSH 的凭据边界管理对话路由。API Key 只保存在服务器；配置更新只影响之后发起的请求。';}
  ui['connection-info'].replaceChildren();
  for (const [label, value, state_, hint] of [['服务', location.host], ['连接', state.config.desktop_local ? '电脑本地 Agent · 本地 Harness' : `${state.transport.carrier === 'securewire' ? '加密直连' : 'HTTP/SSH'} · 协议 v${state.transport.protocol || '?'}`], ['模型', state.config.model], ['模式', state.config.desktop_local ? (state.config.demo ? '本地运行 · 可添加模型 API' : '本地运行 · 自定义模型 API') : state.config.demo ? '本地演示，无真实模型' : '自定义模型 API'], ['时区', state.config.time_zone], ['提醒', '服务端收件箱，无关闭应用推送'], ['网页抓取', state.config.web_fetch ? '限定域名，已开启' : '未开启'], ['网页搜索', state.config.web_search ? '自定义端点，已开启' : '未开启'], ['图像生成', state.config.image_generation ? '已就绪' : (state.config.image_reason || '不可用'), state.config.image_generation ? 'on' : 'off'], ['响应期限', `${state.config.timeout_seconds} 秒`]]) {
    const dt = document.createElement('dt'), dd = document.createElement('dd'); dt.textContent = label; dd.textContent = value; if (state_) dd.dataset.state = state_; if (hint) dd.title = hint; ui['connection-info'].append(dt, dd);
  }
  const addVersion = (label, version) => {
    const name = document.createElement('dt'), value = document.createElement('dd');
    name.textContent = label;
    value.textContent = version;
    ui['connection-info'].prepend(name, value);
    return value;
  };
  const serverVersion = addVersion('服务端版本', '正在读取…');
  void json('/api/status').then(status => { serverVersion.textContent = status.version || '未知'; })
    .catch(() => { serverVersion.textContent = '暂不可用'; });
  if (inNativeShell) {
    const installed = addVersion('Android 已安装版本', '正在读取…');
    void installedAndroidVersion().then(version => { installed.textContent = version || '未知'; });
  }
  ui['settings-dialog'].showModal(); deviceAuth.refreshManagement();
  modelConfigs.refresh();
  if(state.config?.device_admin) channelUI.refresh().catch(handleError);
  hostTools.refresh();
  advancedAgentSettings.refresh();
});
ui['close-settings'].addEventListener('click', () => ui['settings-dialog'].close());
window.addEventListener('beforeinstallprompt', event => { event.preventDefault(); installPrompt = event; ui.install.hidden = false; });
ui.install.addEventListener('click', async () => { if (installPrompt) { await installPrompt.prompt(); installPrompt = null; ui.install.hidden = true; } });
function networkStatus() { ui['offline-banner'].hidden = navigator.onLine; transportNetworkChanged(state.transport); updateUI(); }
window.addEventListener('online', networkStatus); window.addEventListener('offline', networkStatus); networkStatus();
window.addEventListener('chat-transport-resync', () => {
  if (!state.token) return;
  state.transport.resync = false;
  Promise.allSettled([refreshSessions(), turnUI.refresh(), lifeUI.refresh({auto:false}), activitiesUI.refresh()]).finally(updateUI);
});
if ('serviceWorker' in navigator && window.isSecureContext) navigator.serviceWorker.register('/sw.js').catch(() => {});
async function restoreConnection() {
  storage.remove('chat-token'); persistent.clear();
  updateUI(); await deviceAuth.start();
}
window.addEventListener('chat-native-session-required',()=>{
  if(state.authKind==='device' && state.token)renewDeviceSession().catch(error=>{deviceAuth.showError(error);notice(error.message);});
  else deviceAuth.start();
});

function launchAccessToken(){
  const params=new URLSearchParams(location.hash.startsWith('#')?location.hash.slice(1):'');
  const token=params.get('access_token')||'';
  if(!token)return '';
  history.replaceState(null,'',location.pathname+location.search);
  return /^[A-Za-z0-9_-]{32,256}$/.test(token)?token:'';
}
const localLaunchToken=launchAccessToken();
if(localLaunchToken)connect(localLaunchToken,'owner');else restoreConnection();

function roleName(id = state.roleID) { return state.roles.find(role => role.id === id)?.name || id; }
async function loadRoles() {
  const roles = await json('/api/roles');
  state.roles = roles.filter(role => role.id === 'companion');
  if (!state.roles.length) throw new Error('统一角色配置不可用');
}
function dialogMessage(id, message = '') { ui[id].textContent = message; ui[id].hidden = !message; }
function memoryURL(id = '') { return `/api/memory${id ? `/${encodeURIComponent(id)}` : ''}?role_id=${encodeURIComponent(state.roleID)}`; }
async function refreshMemoryCount() {
  if (!state.token) return;
  const role = state.roleID;
  const entries = await json(memoryURL());
  if (role !== state.roleID) return;
  const count = entries.filter(entry => entry.status === 'pending').length;
  ui['memory-count'].textContent = String(count); ui['memory-count'].hidden = !count;
}
function resetMemoryForm() {
  state.memoryEditing = null; ui['memory-content'].value = ''; ui['memory-status'].value = 'approved';
  ui['memory-form-label'].textContent = '手动添加记忆'; ui['memory-save'].textContent = '确认并保存'; ui['memory-cancel-edit'].hidden = true;
}
function renderMemories() {
  ui['memory-list'].replaceChildren();
  document.querySelectorAll('[data-memory-filter]').forEach(button => button.classList.toggle('selected', button.dataset.memoryFilter === state.memoryFilter));
  const entries = state.memories.filter(entry => entry.status === state.memoryFilter);
  if (!entries.length) { const empty = document.createElement('div'); empty.className = 'memory-empty'; empty.textContent = state.memoryFilter === 'pending' ? '还没有待审核的记忆。你可以手动添加，或明确告诉助手“记住……” 。' : '这个角色还没有已审核的记忆。确认候选后，它就可以用于新会话。'; ui['memory-list'].append(empty); }
  for (const entry of entries) {
    const article = document.createElement('article'); article.className = 'memory-entry'; article.dataset.memoryId = entry.id;
    const content = document.createElement('p'); content.className = 'memory-entry-content'; content.textContent = entry.content;
    const footer = document.createElement('div'); footer.className = 'memory-entry-footer';
    const messageID = /^agent:(msg_[0-9a-f]+)$/.exec(entry.source || '')?.[1];
    const source = document.createElement('span'); source.className = 'memory-entry-source'; source.textContent = `${entry.source?.startsWith('merged:') ? '合并记录' : entry.source === 'agent' || messageID ? '助手提议' : '手动添加'} · ${new Date(entry.updated_at).toLocaleDateString('zh-CN')}`;
    const actions = document.createElement('div'); actions.className = 'memory-entry-actions';
    const action = (label, className, handler) => { const button = document.createElement('button'); button.type = 'button'; button.className = className; button.textContent = label; button.addEventListener('click', handler); actions.append(button); };
    const quote = document.createElement('p'); quote.className = 'memory-entry-content'; quote.hidden = true;
    if (messageID && entry.session_id) action('查看原话', 'edit', async () => {
      if (!quote.hidden) { quote.hidden = true; return; }
      quote.hidden = false;
      quote.textContent = '正在读取来源…';
      try {
        const history = await json(`/api/sessions/${encodeURIComponent(entry.session_id)}/messages`);
        const message = history.messages?.find(item => item.id === messageID && item.role === 'user');
        quote.textContent = message ? [...message.content].slice(0, 500).join('') : '原消息已不可用。';
      } catch { quote.textContent = '原消息已不可用。'; }
    });
    if (entry.status === 'pending') action('确认使用', 'approve', () => memoryAction(async () => { await json(memoryURL(entry.id), { method: 'PATCH', body: JSON.stringify({ status: 'approved', revision: entry.revision }) }); state.memoryFilter = 'approved'; dialogMessage('memory-message', '已审核，这条事实可以用于当前角色的新请求。'); }));
    action('编辑', 'edit', () => { state.memoryEditing = entry; ui['memory-content'].value = entry.content; ui['memory-status'].value = entry.status; ui['memory-form-label'].textContent = '修改这条记忆'; ui['memory-save'].textContent = '更新记忆'; ui['memory-cancel-edit'].hidden = false; ui['memory-content'].focus(); });
    action('删除', 'delete', () => { if (confirm('删除这条长期记忆？它将不再用于之后的记忆检索，已有聊天记录不会被删除。')) memoryAction(async () => { await json(`${memoryURL(entry.id)}&revision=${entry.revision}`, { method: 'DELETE' }); if (state.memoryEditing?.id === entry.id) resetMemoryForm(); dialogMessage('memory-message', '记忆已删除。'); }); });
    footer.append(source, actions); article.append(content, footer, quote); ui['memory-list'].append(article);
  }
  const count = state.memories.filter(entry => entry.status === 'pending').length; ui['memory-count'].textContent = String(count); ui['memory-count'].hidden = !count;
}
async function loadMemories() { const role = state.roleID; const entries = await json(memoryURL()); if (role !== state.roleID) return; state.memories = entries; renderMemories(); }
async function memoryAction(work) {
  ui['memory-save'].disabled = true; ui['memory-export'].disabled = true;
  ui['memory-list'].querySelectorAll('button').forEach(button => { button.disabled = true; });
  try { await work(); await loadMemories(); }
  catch (error) { if (error.status === 401) handleError(error); else dialogMessage('memory-message', error.message); }
  finally { ui['memory-save'].disabled = false; ui['memory-export'].disabled = false; ui['memory-list'].querySelectorAll('button').forEach(button => { button.disabled = false; }); }
}
ui['memory-open'].addEventListener('click', async () => {
  drawer(false); resetMemoryForm(); dialogMessage('memory-message'); ui['memory-role-name'].textContent = roleName(); state.memoryFilter = 'approved'; state.memories = [];
  ui['memory-list'].replaceChildren(); ui['memory-dialog'].showModal();
  await memoryAction(async () => {});
});
ui['memory-close'].addEventListener('click', () => ui['memory-dialog'].close());
ui['memory-cancel-edit'].addEventListener('click', resetMemoryForm);
ui['memory-status'].addEventListener('change', () => { if (!state.memoryEditing) ui['memory-save'].textContent = ui['memory-status'].value === 'approved' ? '确认并保存' : '保存候选'; });
ui['memory-form'].addEventListener('submit', event => {
  event.preventDefault();
  const content = ui['memory-content'].value.trim(), status = ui['memory-status'].value;
  if (!content || new TextEncoder().encode(content).length > 4096) { dialogMessage('memory-message', '记忆内容需为 1–4096 字节。'); return; }
  memoryAction(async () => {
    const editing = state.memoryEditing;
    const saved = await json(memoryURL(editing?.id), { method: editing ? 'PATCH' : 'POST', body: JSON.stringify({ content, status, ...(editing ? { revision: editing.revision } : {}) }) });
    state.memoryFilter = saved.status; resetMemoryForm(); dialogMessage('memory-message', saved.status === 'approved' ? '记忆已保存，可以用于本角色的之后对话。' : '已保存为候选，审核后才会用于对话。');
  });
});
for (const button of document.querySelectorAll('[data-memory-filter]')) button.addEventListener('click', () => { state.memoryFilter = button.dataset.memoryFilter; renderMemories(); });
ui['memory-export'].addEventListener('click', async () => {
  try { const role = state.roleID; const response = await request(memoryURL('export')); saveMarkdown(await response.text(), `${role}-memory.md`); }
  catch (error) { dialogMessage('memory-message', error.message); }
});
const documentKeys = { 'IDENTITY.md': 'identity', 'RULES.md': 'rules', 'PROFILE.md': 'profile' };
function showRoleDocument() { if (state.roleDocument) ui['role-content'].value = state.roleDocument[documentKeys[ui['role-file'].value]]; }
function showRoleSkills() {
  ui['role-skills'].replaceChildren();
  for (const skill of state.roleDocument?.skills || []) { const details = document.createElement('details'); details.className = 'role-skill'; const summary = document.createElement('summary'); summary.textContent = skill.name; const content = document.createElement('div'); content.className = 'role-skill-body'; content.textContent = skill.body; details.append(summary, content); ui['role-skills'].append(details); }
  if (!state.roleDocument?.skills.length) ui['role-skills'].textContent = '当前角色还没有 Skills。';
}
ui['role-open'].addEventListener('click', async () => {
  const roleID = state.roleID; state.roleDocument = null;
  drawer(false); dialogMessage('role-message'); ui['role-content'].value = ''; ui['role-skills'].replaceChildren(); ui['role-id-label'].textContent = state.roleID; ui['role-title'].textContent = `${roleName()} · 角色设置`; ui['role-dialog'].showModal();
  ui['role-save'].disabled = true;
  try { const document = await json(`/api/roles/${encodeURIComponent(roleID)}`); if (state.roleID !== roleID) return; state.roleDocument = document; showRoleDocument(); showRoleSkills(); }
  catch (error) { dialogMessage('role-message', error.message); }
  finally { ui['role-save'].disabled = false; }
});
ui['role-close'].addEventListener('click', () => ui['role-dialog'].close());
ui['role-file'].addEventListener('change', showRoleDocument);
ui['role-form'].addEventListener('submit', async event => {
  event.preventDefault(); const content = ui['role-content'].value;
  if (!state.roleDocument || state.roleDocument.id !== state.roleID) { dialogMessage('role-message', '请先等待当前角色文档加载完成。'); return; }
  const roleID = state.roleDocument.id;
  if (!content.trim() || new TextEncoder().encode(content).length > 16384) { dialogMessage('role-message', '文档内容需为 1–16384 字节。'); return; }
  ui['role-save'].disabled = true;
  try { const document = await json(`/api/roles/${encodeURIComponent(roleID)}`, { method: 'PATCH', body: JSON.stringify({ file: ui['role-file'].value, content }) }); if (state.roleID !== roleID) return; state.roleDocument = document; await loadRoles(); renderSessions(); dialogMessage('role-message', '当前文档已保存，之后的新请求会使用这份配置。'); }
  catch (error) { dialogMessage('role-message', error.message); }
  finally { ui['role-save'].disabled = false; }
});
function showSummary() {
  ui['summary-details'].hidden = !state.summary; ui['summary-content'].textContent = state.summary?.content || '';
}
ui['compact-context'].addEventListener('click', async () => {
  if (!state.current || state.loading || state.streaming || state.external) return;
  state.compacting = true; updateUI(); ui['compact-message'].textContent = '正在整理较早的对话，完整记录会保留…';
  try { const result = await json(`/api/sessions/${state.current}/compact`, { method: 'POST' }); state.summary = result.summary; showSummary(); ui['compact-message'].textContent = result.changed ? '已整理较早的对话。最近几轮与完整记录保持不变。' : '当前会话还很短，暂时不需要整理。'; }
  catch (error) { ui['compact-message'].textContent = error.message; }
  finally { state.compacting = false; updateUI(); }
});
