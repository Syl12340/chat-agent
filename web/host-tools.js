const $ = id => document.getElementById(id);

// This switch controls host diagnostics/fixed operations, not the app's ordinary
// workspace shell. Keep the help visible for auto-granted instances as well.
const CONVERSATION = 'conversation';
const OPERATIONS = 'operations';

export function createHostTools({state,json,onError}) {
  const control=$('permission-control'), picker=$('permission-picker');
  const help=document.createElement('p');
  help.id='permission-description'; help.className='permission-description'; help.hidden=true;
  control?.after(help);
  picker?.setAttribute('aria-describedby',help.id);
  let value=null, pending=false, pendingChoice=null, failure='';

  const options=()=>{
    picker.replaceChildren(new Option('运维关闭',CONVERSATION),new Option('允许服务器运维',OPERATIONS));
  };
  const grantedNow=()=>{
    const session=state.current;
    if(!session||!value) return false;
    return (value.sessions||[]).includes(session)||(value.env_sessions||[]).includes(session);
  };
  const describe=(granted,fromEnv)=>{
    const scope=value?.scope_label||'服务器';
    if(fromEnv) return `${scope}运维由部署配置开放，不能在这里关闭。维护动作仍按实际工具策略授权。`;
    return granted
      ? `当前会话已开放${scope}巡检和已配置的运维动作。需要批准的动作会另行询问。`
      : `${scope}运维访问关闭；此开关不控制应用内的工作区工具。`;
  };

  const render=()=>{
    if(!control||!picker) return;
    const admin=Boolean(state.config?.device_admin);
    help.hidden=!admin||!value;
    if (!help.hidden) {
      const workspace=value.workspace_available
        ? (value.shell_available ? '应用内普通会话可使用受限 shell。只读与工作区写入是单次命令的范围；沙箱不能修改范围外的服务器文件。' : '已配置工作区文件工具；当前执行端没有可用的受限 shell。')
        : '当前执行端未配置工作区。';
      help.textContent=workspace+' '+describe(Boolean(value.auto_grant)||grantedNow(),Boolean(value.auto_grant)||(value.env_sessions||[]).includes(state.current));
    }
    const available=Boolean(value?.configured)&&!value?.auto_grant;
    const session=Boolean(state.current);
    if(failure&&!value) { control.hidden=true; return; }
    control.hidden=!admin||!available;
    if(control.hidden) return;
    const fromEnv=Boolean(state.current&&(value.env_sessions||[]).includes(state.current));
    const granted=pending&&pendingChoice!==null ? pendingChoice===OPERATIONS : grantedNow();
    if(picker.options.length!==2) options();
    picker.value=granted?OPERATIONS:CONVERSATION;
    picker.disabled=pending||!session||fromEnv;
    const text=describe(granted,fromEnv);
    picker.title=text;
    picker.setAttribute('aria-label',`服务器运维访问：${granted?'允许服务器运维':'运维关闭'}`);
    control.dataset.state=granted?'operations':CONVERSATION;
  };

  async function refresh(){
    if(!control||!picker) return;
    options();
    if(!state.config?.device_admin){control.hidden=true;help.hidden=true;value=null;return;}
    try{
      value=await json('/api/host-tools');
      failure='';
    }catch(error){
      // 管理员之外的角色拿不到这份状态；那是权限边界，不是错误页面。
      value=null; failure=error?.message||'';
      if(error?.status!==401&&error?.status!==403) onError(error);
    }
    render();
  }

  picker?.addEventListener('change',async()=>{
    const session=state.current;
    if(!session||pending||!value) return;
    const want=picker.value===OPERATIONS;
    if(want&&!grantedNow()){
      const scope=value.scope_label||'服务器';
      const granted=window.confirm(`为当前会话开放${scope}巡检和已配置的运维动作？\n\n需要批准的动作仍会单独询问。这个开关不改变沙箱 shell 的文件和网络边界。`);
      if(!granted){picker.value=CONVERSATION;return;}
    }
    pending=true; pendingChoice=picker.value; render();
    try{
      value=await json('/api/host-tools/sessions',{method:'POST',body:JSON.stringify({session,allow:want})});
      failure='';
    }catch(error){
      failure=error.message; onError(error);
      try{value=await json('/api/host-tools');}catch{/* 保留上一次已知状态，别把控件留在猜测上 */}
    }finally{pending=false; pendingChoice=null; render();}
  });

  return {refresh,clear(){if(control)control.hidden=true;help.hidden=true;value=null;failure='';pending=false;pendingChoice=null;}};
}
