// Image drafts stay on this device until Send. Server image references, never
// credentials or base64, are retained by the durable submission queue.
import {composerIdentity,createComposerPreferences,validatePreference} from '/composer-preferences.js';
import { Features, supports } from '/native-capabilities.js';
const SAFE_ID = /^[A-Za-z0-9_-]{1,128}$/;
const LEVELS = {off:'关闭思考',medium:'思考 · 中',high:'思考 · 高',ultra:'思考 · 超高'};
const abort = () => new DOMException('会话已变化','AbortError');

async function imageSize(file) {
  const data = new Uint8Array(await file.slice(0,262144).arrayBuffer());
  const view = new DataView(data.buffer);
  if (data.length >= 24 && data[0] === 137 && data[1] === 80 && data[2] === 78 && data[3] === 71 && view.getUint32(4) === 0x0d0a1a0a) {
    return {width:view.getUint32(16),height:view.getUint32(20),type:'image/png'};
  }
  if (data[0] === 255 && data[1] === 216) {
    let offset = 2;
    while (offset+4 <= data.length) {
      if (data[offset++] !== 255) break;
      while (data[offset] === 255) offset++;
      const marker = data[offset++];
      if (marker === 217 || marker === 218) break;
      if (marker === 1 || marker >= 208 && marker <= 215) continue;
      if (offset+2 > data.length) break;
      const length = view.getUint16(offset);
      if (length < 2 || offset+length > data.length) break;
      if ([192,193,194,195,197,198,199,201,202,203,205,206,207].includes(marker) && length >= 7) {
        return {height:view.getUint16(offset+3),width:view.getUint16(offset+5),type:'image/jpeg'};
      }
      offset += length;
    }
  }
  throw new Error('请选择有效的 JPEG 或 PNG 图片。');
}

async function prepareImage(file) {
  if (!file.size || file.size > 12*1024*1024) throw new Error('原图不能超过 12 MiB，请先缩小图片。');
  const size = await imageSize(file);
  if (!size.width || !size.height || size.width*size.height > 40000000) throw new Error('图片尺寸过大，请先缩小后再添加。');
  const ratio = Math.min(1,1600/Math.max(size.width,size.height));
  const width = Math.max(1,Math.round(size.width*ratio)), height = Math.max(1,Math.round(size.height*ratio));
  let source, temporary;
  try {
    if (window.createImageBitmap) source = await createImageBitmap(file,{imageOrientation:'from-image',resizeWidth:width,resizeHeight:height,resizeQuality:'high'});
    else {
      temporary = URL.createObjectURL(file);
      source = new Image(); source.src = temporary;
      await source.decode();
    }
    const canvas = document.createElement('canvas');
    const scale = Math.min(1,1600/Math.max(source.width || source.naturalWidth,source.height || source.naturalHeight));
    canvas.width = Math.max(1,Math.round((source.width || source.naturalWidth)*scale));
    canvas.height = Math.max(1,Math.round((source.height || source.naturalHeight)*scale));
    const context = canvas.getContext('2d');
    if (!context) throw new Error('这台设备暂时无法处理图片，请更新客户端或浏览器。');
    context.drawImage(source,0,0,canvas.width,canvas.height);
    const blob = await new Promise(resolve => canvas.toBlob(resolve,size.type,.85));
    canvas.width = canvas.height = 1;
    if (!blob || blob.size > 4*1024*1024) throw new Error('处理后的图片超过 4 MiB，请缩小后再试。');
    return blob;
  } finally {
    source?.close?.();
    if (temporary) URL.revokeObjectURL(temporary);
  }
}

export function createChatInput({state,request,json,createSession,notice,onChange,onImageLoad}) {
  const $ = id => document.getElementById(id);
  const picker = $('model-picker'), thinking = $('thinking-picker'), add = $('image-add'), files = $('image-files');
  const camera = $('camera-file'), cameraItem = $('pick-camera'), photos = $('pick-photos'), documents = $('pick-courseware');
  const strip = $('image-drafts'), hint = $('image-hint'), preview = $('image-viewer'), large = $('image-viewer-image');
  let epoch = 0, drafts = [], options = null, loading = false, selecting = false, uploads = null, model = '', level = 'off';
  let historyScope = '', boundRole = state.roleID, boundSession = state.current;
  let preferences=null, preferenceScope='', preferenceLoad=0, fallbackNotice='';
  // The React panel renders the same choice as the native selects. It reads and
  // writes through this module so the selection keeps a single owner.
  const optionsListeners = new Set();
  const nativeShell=/ChatAgentAndroid\//.test(navigator.userAgent);
  // Image upload needs the native file chooser. Ask what the shell supports rather
  // than comparing version strings, and re-ask once the bridge opens: the shell
  // injects it on page finished, which is later than this module runs.
  const canPickImages=()=>!nativeShell || supports(Features.filePicker);
  // The bridge arrives after this module runs, so refresh the picker state once it
  // does instead of leaving the first (pessimistic) answer in place.
  if(nativeShell) window.addEventListener('chat-native-ready',()=>{try{lock();}catch{/* nothing rendered yet */}},{once:true});
  const cache = new Map();
  const pendingImages = new WeakMap();
  const observer = window.IntersectionObserver ? new IntersectionObserver(entries => {
    for (const entry of entries) if (entry.isIntersecting) {
      observer.unobserve(entry.target);
      const details = pendingImages.get(entry.target);
      if (details) loadHistoryImage(entry.target,details);
    }
  },{root:$('conversation'),rootMargin:'200px'}) : null;
  function browserStorage(){try{return localStorage;}catch{return null;}}
  async function loadPreferences(stamp) {
    const scope=composerIdentity(state.config,state.authKind), ticket=++preferenceLoad;
    let native=null, initial=null;
    if(nativeShell && scope) {
      if(!window.ChatAndroidPreferences)await new Promise(resolve=>{
        const done=()=>{clearTimeout(timer);window.removeEventListener('chat-native-ready',done);resolve();};
        const timer=setTimeout(done,2500);window.addEventListener('chat-native-ready',done);
      });
      valid(stamp);
      native=window.ChatAndroidPreferences;
      if(native)try{initial=validatePreference(await native.load(scope));}catch{notice('本机偏好暂时无法读取，本次仍可选择模型和思考档位。');}
      else notice('本机偏好桥未就绪，当前设置可能无法跨应用重启保留。');
    }
    valid(stamp);if(ticket!==preferenceLoad)throw abort();
    preferenceScope=scope;
    preferences=createComposerPreferences({storage:browserStorage(),origin:location.origin,scope,initial,
      onSave:native ? value=>native.save(scope,value).catch(()=>notice('本机偏好暂未保存，当前聊天不受影响。')) : undefined});
  }
  function selectedModel() { return options?.models.find(item => item.id === model); }
  function valid(stamp) { if (stamp !== epoch || !state.token) throw abort(); }
  function syncScope() {
    if (boundRole !== state.roleID || boundSession !== state.current) clearDrafts();
    boundRole = state.roleID; boundSession = state.current;
    const scope = `${state.roleID}:${state.current || ''}`;
    if (scope !== historyScope) { clearCache(); historyScope = scope; }
  }
  function lock() {
    const locked = !state.token || state.loading || state.compacting || state.submitting || state.submitUnknown || selecting || state.imageBusy;
    const model = selectedModel();
    const noPicker = !canPickImages();
    const noVision = Boolean(model) && !model.vision;
    picker.disabled = locked || !options;
    thinking.disabled = locked || !options;
    const imageUnavailable = locked || noPicker || noVision || !model || drafts.length >= 3;
    const allowDocuments = !nativeShell || supports(Features.documentPicker);
    photos.disabled = imageUnavailable;
    cameraItem.hidden = nativeShell || !matchMedia('(pointer: coarse)').matches;
    cameraItem.disabled = imageUnavailable;
    documents.disabled = locked || !allowDocuments || !state.config;
    documents.title = allowDocuments ? '' : '当前 APK 暂不支持选择学习资料';
    add.disabled = locked || (photos.disabled && documents.disabled && !(nativeShell && supports(Features.voice)));
    files.disabled = camera.disabled = imageUnavailable;
    strip.querySelectorAll('button').forEach(button => { button.disabled = locked; });
    if (state.imageBusy) hint.textContent = '正在上传图片…';
    else if (selecting) hint.textContent = '正在处理图片…';
    else if (drafts.length) hint.textContent = `${drafts.length}/3 张图片 · 点击发送后上传并交给所选模型理解`;
    else hint.textContent = '';
    hint.hidden = !hint.textContent;
    const materialHint = $('material-hint');
    materialHint.textContent = noPicker ? '此设备暂不支持选择图片。' : noVision ? '当前模型不支持读图，可在顶栏更换模型。' : '';
    materialHint.hidden = !materialHint.textContent;
  }
  function renderDrafts() {
    strip.replaceChildren(); strip.hidden = !drafts.length;
    for (const draft of drafts) {
      const tile = document.createElement('div'); tile.className = 'image-draft';
      const image = document.createElement('img'); image.src = draft.url; image.alt = '待发送图片';
      const button = document.createElement('button'); button.type = 'button'; button.textContent = '×'; button.setAttribute('aria-label','移除这张图片');
      button.addEventListener('click',() => removeDraft(draft));
      tile.append(image,button); strip.append(tile);
    }
    state.draftImageCount = drafts.length;
    lock(); onChange();
  }
  function cleanupUploaded(draft) {
    if (!draft.remote || !draft.session || !state.token) return;
    json(`/api/sessions/${encodeURIComponent(draft.session)}/images/${encodeURIComponent(draft.remote.id)}`,{method:'DELETE'}).catch(error => {
      if (error.name !== 'AbortError' && error.status !== 404 && error.status !== 409) notice('临时图片暂未清理，可随这条会话一起删除。');
    });
  }
  function removeDraft(draft) {
    if (state.submitting || state.submitUnknown || state.imageBusy) return;
    drafts = drafts.filter(item => item !== draft);
    URL.revokeObjectURL(draft.url); cleanupUploaded(draft); renderDrafts();
  }
  function clearDrafts(discardUploaded = true) {
    epoch++; uploads?.abort(); uploads = null; selecting = false; state.imageBusy = false;
    for (const draft of drafts) { URL.revokeObjectURL(draft.url); if (discardUploaded) cleanupUploaded(draft); }
    drafts = []; files.value = ''; camera.value = ''; state.draftImageCount = 0; renderDrafts();
  }
  async function choose(selected) {
    if (files.disabled || selecting || !selected?.length) return;
    const available = 3-drafts.length;
    if (selected.length > available) notice('每条消息最多添加 3 张图片。');
    const stamp = epoch; selecting = true; state.imageBusy = true; lock(); onChange();
    try {
      for (const file of Array.from(selected).slice(0,available)) {
        const blob = await prepareImage(file); valid(stamp);
        drafts.push({blob,url:URL.createObjectURL(blob),remote:null,session:null});
      }
      valid(stamp); renderDrafts();
    } catch (error) { if (error.name !== 'AbortError') notice(error.message || '图片暂时无法读取，请重试。'); }
    finally { if (stamp === epoch) { selecting = false; state.imageBusy = false; files.value = ''; camera.value = ''; renderDrafts(); } }
  }
  function renderOptions(override) {
    const resolved=preferences?.resolve(options,override) || {model:options.default_model,thinking:options.default_thinking || 'off',fallback:''};
    model=resolved.model;level=resolved.thinking;
    picker.replaceChildren();
    for (const item of options.models) { const option = document.createElement('option'); option.value=item.id; option.textContent=item.label || item.id; picker.append(option); }
    if (!selectedModel()) model = options.default_model;
    if (!selectedModel()) model = options.models[0]?.id || '';
    picker.value = model;
    const available = selectedModel()?.thinking || ['off'];
    if (!available.includes(level)) level = available.includes('off') ? 'off':available[0] || 'off';
    thinking.replaceChildren();
    for (const item of ['off','medium','high','ultra'].filter(item => available.includes(item))) {
      const option=document.createElement('option'); option.value=item; option.textContent=LEVELS[item]; thinking.append(option);
    }
    thinking.value = level; $('model-label').textContent = selectedModel()?.label || model || 'chat-agent';
    picker.title=`对话模型 · ${selectedModel()?.label || model}`;
    thinking.title=resolved.fallback==='thinking' ? '已使用可用思考档位；原偏好仍保留' : `此模型会记住你手选的档位 · ${LEVELS[level]}`;
    thinking.setAttribute('aria-label',`思考强度：${LEVELS[level]}，按模型记忆`);
    const warning=resolved.fallback ? `${resolved.fallback}:${model}:${level}` : '';
    if(warning && warning!==fallbackNotice)notice(resolved.fallback==='model' ? '上次的模型暂不可用，已切换可用模型；原偏好仍保留。' : '上次的思考档位暂不可用，已使用可用档位；原偏好仍保留。');
    fallbackNotice=warning;lock();
    for (const listener of optionsListeners) { try { listener(); } catch { /* a listener must not break the composer */ } }
  }
  // The panel funnels into the same steps a change event takes, so remembering
  // the choice, rejecting an unavailable level and the vision check stay in one place.
  function applyModelSelection(nextModel, nextThinking) {
    if (!options || picker.disabled) return;
    const target = options.models.find(item => item.id === nextModel);
    if (!target) return;
    const allowed = target.thinking;
    model = target.id;
    level = allowed.includes(nextThinking) ? nextThinking : (allowed.includes('off') ? 'off' : allowed[0] || 'off');
    preferences?.rememberModel(model);
    preferences?.rememberThinking(model, level);
    renderOptions({ model, thinking: level });
    onChange();
  }
  async function refreshOptions() {
    if (!state.token || loading) return;
    const stamp = epoch; loading = true;
    try {
      const value = await json('/api/chat/options'); valid(stamp);
      if (!Array.isArray(value.models) || !value.models.length || value.models.length > 64) throw new Error('暂无可用的对话模型。');
      options = {default_model:value.default_model,default_thinking:value.default_thinking,models:value.models.filter(item => typeof item.id === 'string' && Array.isArray(item.thinking) && item.thinking.some(v=>Object.hasOwn(LEVELS,v)))};
      if(!options.models.length)throw new Error('暂无可用的对话模型。');
      await loadPreferences(stamp);
      renderOptions();
    } catch (error) { if (error.name !== 'AbortError') notice(error.message || '模型列表暂时不可用，请刷新连接。'); }
    finally { loading = false; lock(); onChange(); }
  }
  async function prepare() {
    if (!options || !selectedModel()) throw new Error('模型列表尚未就绪，请稍后重试。');
    if (drafts.length && !selectedModel().vision) throw new Error('这个模型不支持图片，请更换模型或移除图片。');
    const stamp = epoch, selection = {model,thinking:level,image_ids:[]};
    const previous = state.current, role = state.roleID;
    state.imageBusy = true; uploads = new AbortController(); lock(); onChange();
    try {
      if (drafts.length && !state.current) {
        const item = await createSession(); valid(stamp);
        // Creating a first session binds these drafts instead of clearing them.
        if (previous || state.roleID !== role || state.current !== item.id) throw abort();
        boundSession = item.id; boundRole = role;
      }
      const sid = state.current;
      for (const draft of drafts) {
        valid(stamp);
        if (state.current !== sid || state.roleID !== role) throw abort();
        if (!draft.remote) {
          const result = await json(`/api/sessions/${encodeURIComponent(sid)}/images`,{method:'POST',body:draft.blob,headers:{'Content-Type':draft.blob.type},signal:uploads.signal});
          valid(stamp);
          if (!SAFE_ID.test(result.id)) throw new Error('图片保存结果无效，请重试。');
          draft.remote=result; draft.session=sid;
        }
        if (draft.session !== sid) throw new Error('图片所属会话已变化，请重新添加。');
        selection.image_ids.push(draft.remote.id);
      }
      valid(stamp); return selection;
    } finally { if (stamp === epoch) { state.imageBusy=false; uploads=null; lock(); onChange(); } }
  }
  function accepted(payload) {
    if (payload.session !== state.current) return;
    const ids = payload.image_ids || [];
    if (drafts.length && drafts.every(draft => ids.includes(draft.remote?.id))) clearDrafts(false);
  }
  async function restoreUploaded(selection = {}) {
    const ids=selection.image_ids || [];
    if (drafts.length && JSON.stringify(drafts.map(draft=>draft.remote?.id))!==JSON.stringify(ids)) throw new Error('输入区还有其他图片，请先移除，再恢复这条消息。');
    if (options?.models.some(item=>item.id===selection.model)) renderOptions({model:selection.model,thinking:selection.thinking || 'off'});
    if (!ids.length || drafts.length) return;
    const stamp=epoch, session=state.current;
    const recovered=[];
    state.imageBusy=true; uploads=new AbortController(); lock(); onChange();
    try {
      for (const id of ids) {
        if (!SAFE_ID.test(id)) throw new Error('图片标识无效，请重新添加。');
        const response=await request(`/api/sessions/${encodeURIComponent(session)}/images/${encodeURIComponent(id)}`,{signal:uploads.signal});
        const blob=await response.blob(); valid(stamp);
        if (session!==state.current || blob.size>4*1024*1024 || !['image/jpeg','image/png'].includes(blob.type)) throw new Error('图片暂时无法恢复，请重新添加。');
        recovered.push({blob,url:URL.createObjectURL(blob),remote:{id},session});
      }
      valid(stamp); drafts=recovered;
    } catch(error) { for(const draft of recovered)URL.revokeObjectURL(draft.url); throw error; }
    finally { if (stamp===epoch) { state.imageBusy=false; uploads=null; renderDrafts(); } }
  }
  function showImage(url) { large.src=url; if (!preview.open) preview.showModal(); }
  function clearCache() {
    observer?.disconnect(); preview.close(); large.removeAttribute('src');
    for (const item of cache.values()) { item.controller.abort(); if (item.url) URL.revokeObjectURL(item.url); }
    cache.clear();
  }
  async function loadHistoryImage(tile,{session,id,stamp}) {
    if (!tile.isConnected || stamp !== epoch || session !== state.current) return;
    const key = `${session}:${id}`;
    let item = cache.get(key);
    if (item) { cache.delete(key); cache.set(key,item); }
    else {
      // Drafts also own up to three URLs, so history keeps at most 29.
      while (cache.size >= 29) {
        const first = cache.keys().next().value, old = cache.get(first);
        old.controller.abort(); if (old.url) URL.revokeObjectURL(old.url); cache.delete(first);
      }
      item={controller:new AbortController(),url:null,promise:null}; cache.set(key,item);
      item.promise=(async()=>{
        const response=await request(`/api/sessions/${encodeURIComponent(session)}/images/${encodeURIComponent(id)}`,{signal:item.controller.signal});
        const blob=await response.blob();
        if (blob.size>4*1024*1024 || !['image/png','image/jpeg'].includes(blob.type)) throw new Error('图片内容不可用');
        if (stamp!==epoch || item.controller.signal.aborted || session!==state.current) throw abort();
        item.url=URL.createObjectURL(blob); return item.url;
      })();
    }
    tile.textContent='正在读取图片…';
    try {
      const url=await item.promise;
      if (!tile.isConnected || stamp!==epoch || session!==state.current) return;
      const image=document.createElement('img'); image.alt='对话中的图片'; image.loading='lazy'; image.decoding='async'; image.src=url;
      image.addEventListener('load',()=>onImageLoad?.(),{once:true});
      tile.replaceChildren(image); tile.setAttribute('aria-label','放大查看图片');
      tile.onclick=()=>{
        const saved=cache.get(key)?.url;
        if(saved)showImage(saved);
        else loadHistoryImage(tile,{session,id,stamp}).then(()=>{const current=cache.get(key)?.url;if(current && tile.isConnected)showImage(current);});
      };
    } catch (error) {
      if (cache.get(key)===item && !item.url) cache.delete(key);
      if (!tile.isConnected || stamp!==epoch) return;
      tile.textContent='图片暂不可用 · 点击重试'; tile.onclick=()=>loadHistoryImage(tile,{session,id,stamp});
    }
  }
  // renderInlineImage shows a picture the assistant just produced.
  //
  // It deliberately does not reuse loadHistoryImage: that path refuses to work when
  // the epoch moved on (which happens on every history redraw), so a freshly created
  // tile would stay empty forever. Here the tile is created and filled in one call,
  // and de-duplication is done on the DOM by image id, so a redraw re-renders while a
  // repeat call in the same card does not stack.
  async function renderInlineImage(host,id) {
    if (!host || !state.current || !SAFE_ID.test(id)) return;
    let group = host.querySelector('.message-images');
    if (!group) { group = document.createElement('div'); group.className = 'message-images'; host.append(group); }
    if (group.querySelector(`[data-image-id="${id}"]`)) return;
    const session = state.current;
    const tile = document.createElement('button');
    tile.type = 'button'; tile.className = 'message-image inline'; tile.dataset.imageId = id;
    tile.textContent = '正在读取图片…';
    group.append(tile);
    try {
      const response = await request(`/api/sessions/${encodeURIComponent(session)}/images/${encodeURIComponent(id)}`);
      const blob = await response.blob();
      if (blob.size > 4*1024*1024 || !['image/png','image/jpeg'].includes(blob.type)) throw new Error('图片内容不可用');
      if (!tile.isConnected) return;
      const url = URL.createObjectURL(blob);
      const image = document.createElement('img');
      image.alt = '生成的图片'; image.loading = 'lazy'; image.decoding = 'async'; image.src = url;
      image.addEventListener('load',()=>onImageLoad?.(),{once:true});
      tile.replaceChildren(image);
      tile.setAttribute('aria-label','放大查看图片');
      tile.onclick = () => showImage(url);
    } catch {
      if (!tile.isConnected) return;
      tile.textContent = '图片暂不可用 · 点击重试';
      tile.onclick = () => { tile.remove(); renderInlineImage(host,id); };
    }
  }

  function renderImages(host,images=[],options={}) {
    if (!images.length || !state.current) return;
    const group=document.createElement('div'); group.className='message-images';
    for (const metadata of images.slice(0,3)) {
      if (!SAFE_ID.test(metadata.id)) continue;
      if (options.inline) {
        // A picture this turn produced IS the answer, so load it immediately
        // instead of asking the user to click once more to reveal it.
        renderInlineImage(host,metadata.id);
        continue;
      }
      const button=document.createElement('button'); button.type='button'; button.className='message-image'; button.textContent='点击查看图片';
      const details={session:state.current,id:metadata.id,stamp:epoch}; pendingImages.set(button,details);
      button.onclick=()=>loadHistoryImage(button,details); group.append(button);
      if (observer) observer.observe(button);
    }
    host.append(group);
  }
  files.addEventListener('change',()=>choose(files.files));
  camera.addEventListener('change',()=>choose(camera.files));
  photos.addEventListener('click',()=>files.click());
  cameraItem.addEventListener('click',()=>camera.click());
  $('composer').addEventListener('paste',event=>{
    const selected=Array.from(event.clipboardData?.files || []);
    if (selected.length) { event.preventDefault(); choose(selected); }
  });
  const composer=$('composer');
  composer.addEventListener('dragover',event=>{ if (!add.disabled && event.dataTransfer?.types.includes('Files')) { event.preventDefault(); composer.classList.add('image-dragover'); } });
  composer.addEventListener('dragleave',event=>{ if (!composer.contains(event.relatedTarget)) composer.classList.remove('image-dragover'); });
  composer.addEventListener('drop',event=>{ composer.classList.remove('image-dragover'); if (event.dataTransfer?.files.length) { event.preventDefault(); choose(event.dataTransfer.files); } });
  picker.addEventListener('change',()=>{ if(picker.disabled)return;preferences?.rememberModel(picker.value);renderOptions({model:picker.value});onChange(); });
  thinking.addEventListener('change',()=>{ if(thinking.disabled)return;level=thinking.value;preferences?.rememberThinking(model,level);renderOptions({model,thinking:level});onChange(); });
  $('image-viewer-close').addEventListener('click',()=>preview.close());
  preview.addEventListener('close',()=>large.removeAttribute('src'));
  preview.addEventListener('click',event=>{if(event.target===preview)preview.close();});
  return {refreshOptions,lock,prepare,accepted,restoreUploaded,renderImages,renderInlineImage,syncScope,beforeHistoryRender:()=>observer?.disconnect(),ready:()=>Boolean(options && selectedModel()),hasImages:()=>Boolean(drafts.length),selection:()=>({model,thinking:level,image_ids:[]}),
    // The composer dock shows a context percentage only when the server states
    // the model's capacity; an absent window means the reading stays a token
    // count instead of a share of a guessed denominator.
    contextWindow:()=>Number(selectedModel()?.context_window)||0,
    // The React panel's seam: a read-only snapshot, the write path, and one
    // notification per option render. Nothing else reaches into this module.
    modelState:()=>({models:(options?.models || []).map(item=>({id:item.id,label:item.label || item.id,thinking:item.thinking})),model,thinking:level}),
    applyModelSelection,
    observeOptions(listener){ optionsListeners.add(listener); return () => { optionsListeners.delete(listener); }; },
    clear(){ preferenceLoad++;preferences=null;preferenceScope='';fallbackNotice='';clearDrafts(false); clearCache(); options=null; model=''; level='off'; boundRole=state.roleID; boundSession=null; picker.replaceChildren(); thinking.replaceChildren(); lock(); },
    discard(){ clearDrafts(); clearCache(); boundRole=state.roleID; boundSession=state.current; },
    hasUnsentImages:()=>Boolean(drafts.length)};
}
