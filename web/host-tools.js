const $ = id => document.getElementById(id);

// 会话级权限档位。DeepSeek Harness 把它画在输入框左边（PermissionSelect），
// 而不是收在设置对话框里：改档位和发消息是同一个动作的上下文。
//
// 这里只有两档，因为服务端就是按这个粒度授权的——"运维关闭"和"允许服务器运维"。
// 档位本身不等于执行许可：任何一次维护动作仍然要单独批准，模型也不能给自己
// 授权（/api/host-tools/sessions 只接受设备管理员）。
const CONVERSATION = 'conversation';
const OPERATIONS = 'operations';

export function createHostTools({state,json,onError}) {
  const control=$('permission-control'), picker=$('permission-picker');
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
    if(fromEnv) return `这个会话的${scope}运维权限由服务器配置给出，不能在这里改。`;
    return granted
      ? `当前会话可以查看${scope}状态、日志和版本${value?.shell_available?'，也能在沙箱里读写文件':''}。每次维护动作仍需单独批准。`
      : `当前会话只能用对话和普通工具，不能读写${scope}。`;
  };

  const render=()=>{
    if(!control||!picker) return;
    const admin=Boolean(state.config?.device_admin);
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
    if(!state.config?.device_admin){control.hidden=true;value=null;return;}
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
      const granted=window.confirm(`开启后，这个会话可以查看${scope}状态、日志和版本${value.shell_available?'，也能在沙箱里读写文件':''}。\n\n每次维护动作仍然需要你单独批准。要为当前会话开启吗？`);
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

  return {refresh,clear(){if(control)control.hidden=true;value=null;failure='';pending=false;pendingChoice=null;}};
}
