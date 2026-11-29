const $ = id => document.getElementById(id);

function ensurePanel(){
  let section=$('channel-settings');
  if(section)return section;
  section=document.createElement('section');section.id='channel-settings';section.className='channel-settings';section.hidden=true;section.setAttribute('aria-labelledby','channel-settings-title');
  section.innerHTML='<div class="device-management-heading"><h3 id="channel-settings-title">聊天渠道</h3><button id="channel-refresh" type="button" class="text-button">刷新</button></div><p>应用、QQ 与已配置的 AstrBot 平台共用同一个 Agent。私聊账号只需绑定一次，群聊不会读取私人记忆。</p><div id="channel-gateways" class="channel-list"></div><div id="channel-list" class="channel-list"></div><button id="channel-code" type="button" class="secondary-button">生成 IM 绑定码</button><code id="channel-code-value" class="channel-code" hidden></code><label for="channel-source">把已有 IM 会话接到当前会话</label><select id="channel-source"><option value="">选择一个已有 IM 会话</option></select><button id="channel-link-current" type="button" class="secondary-button" disabled>关联到当前会话</button><p id="channel-status" role="status" hidden></p>';
  // 运维授权开关已经移到输入框左边（会话级权限档位），设置里最新的锚点变成服务器模型一节。
  const anchor=$('model-configs');if(anchor)anchor.before(section);else $('settings-dialog')?.append(section);return section;
}

export function createChannelSettings({json,getSessions,getCurrent,onLinked,onError}) {
  const section=ensurePanel(), gateways=$('channel-gateways'), list=$('channel-list'), code=$('channel-code-value'), source=$('channel-source'), link=$('channel-link-current'), status=$('channel-status');
  const show=value=>{status.textContent=value||'';status.hidden=!value;};
  const mask=value=>value?.length>12?`${value.slice(0,6)}…${value.slice(-4)}`:(value||'');
  async function refresh(){
    if(!section)return;
    const data=await json('/api/channels');
    gateways.replaceChildren();list.replaceChildren();
    const label=value=>value==='qq-official'?'QQ 官方':value==='onebot-v11'?'OneBot':value==='astrbot'?'AstrBot':value;
    for(const item of data.gateways||[]){const row=document.createElement('div');row.className='channel-gateway';const summary=document.createElement('p');const pending=(item.stats?.outbox?.pending||0)+(item.stats?.outbox?.sending||0), unknown=item.stats?.outbox?.unknown||0;summary.textContent=`${label(item.id)} · ${item.enabled?'已启用':'未启用'}${item.enabled?` · ${item.stats?.mappings||0} 个会话 · 待投递 ${pending} · 未确认 ${unknown}`:''}`;row.append(summary);if(item.id==='astrbot'&&item.status){const detail=document.createElement('small');const observed=[item.status.last_platform?`平台 ${item.status.last_platform}`:'',item.status.last_event_at?`最近消息 ${new Date(item.status.last_event_at).toLocaleString()}`:'',item.status.last_poll_at?`最近轮询 ${new Date(item.status.last_poll_at).toLocaleString()}`:''].filter(Boolean);detail.textContent=item.status.ready?`接入前检通过${observed.length?` · ${observed.join(' · ')}`:''}`:`尚未完成真实接入：${(item.status.issues||[]).join('；')}`;row.append(detail);}gateways.append(row);}
    for(const item of data.identities||[]){const row=document.createElement('div');row.className='channel-identity';const strong=document.createElement('strong'),small=document.createElement('small'),remove=document.createElement('button');strong.textContent=label(item.platform);small.textContent=`已绑定 · ${mask(item.remote_user_id)}`;remove.type='button';remove.className='text-button';remove.textContent='解绑';remove.addEventListener('click',async()=>{if(!confirm(`解绑 ${strong.textContent} 的这个账号？之后需要重新使用绑定码。`))return;try{await json(`/api/channels/identities/${encodeURIComponent(item.id)}`,{method:'DELETE'});show('已解绑；未结算的私聊投递已停止。');await refresh();}catch(error){onError(error);}});row.append(strong,small,remove);list.append(row);}
    if(!list.childElementCount){const empty=document.createElement('p');empty.className='channel-empty';empty.textContent='还没有绑定 IM 账号。';list.append(empty);}
    const current = getSessions().find(item => item.id === getCurrent());
    if (current?.channel?.platform === 'qq-official' && current.channel.conversation_kind === 'private') {
      const linked = document.createElement('p');
      linked.textContent = '当前会话与 QQ 私聊共用同一份聊天记录。';
      list.append(linked);
    }
    source.replaceChildren(new Option('选择一个已有 IM 会话',''));
    for(const item of getSessions().filter(value=>value.channel && value.id!==getCurrent()))source.add(new Option(`${item.channel.platform==='qq-official'?'QQ':item.channel.platform} · ${item.title}`,item.id));
    link.disabled=!getCurrent()||!source.value;
    section.hidden=false;
  }
  $('channel-refresh')?.addEventListener('click',()=>refresh().catch(onError));
  $('channel-code')?.addEventListener('click',async()=>{try{const value=await json('/api/channels/link-codes',{method:'POST'});code.textContent=value.code;code.hidden=false;show(`10 分钟内在目标 IM 私聊中发送：绑定 ${value.code}`);}catch(error){onError(error);}});
  source?.addEventListener('change',()=>{link.disabled=!getCurrent()||!source.value;});
  link?.addEventListener('click',async()=>{if(!getCurrent()||!source.value)return;try{await json(`/api/sessions/${encodeURIComponent(getCurrent())}/channel-link`,{method:'POST',body:JSON.stringify({channel_session_id:source.value})});show('后续 IM 消息会进入当前会话；旧会话记录保持不变。');await onLinked();await refresh();}catch(error){onError(error);}});
  return {refresh};
}
