//! 同一个 Windows 会话里只运行一个程序（「安装包、自动更新与下载页」）：
//! 两个程序会抢直连端口和本地库，也妨碍升级。再次双击时叫出已经开着的窗口，自己退出。
//!
//! 用一个有名字的事件：建的时候已经存在，说明有程序在运行；通知它一下，它把主窗口显示出来。

use windows::core::{Error, HSTRING};
use windows::Win32::Foundation::{
    CloseHandle, GetLastError, LocalFree, ERROR_ACCESS_DENIED, ERROR_ALREADY_EXISTS, HANDLE, HLOCAL, WAIT_OBJECT_0,
};
use windows::Win32::Security::Authorization::{ConvertStringSecurityDescriptorToSecurityDescriptorW, SDDL_REVISION_1};
use windows::Win32::Security::{PSECURITY_DESCRIPTOR, SECURITY_ATTRIBUTES};
use windows::Win32::System::Threading::{
    CreateEventExW, SetEvent, WaitForSingleObject, CREATE_EVENT, EVENT_MODIFY_STATE, INFINITE, SYNCHRONIZATION_SYNCHRONIZE,
};
use windows::Win32::UI::WindowsAndMessaging::{AllowSetForegroundWindow, ASFW_ANY};

/// 开发时跑的和安装的可以同时开。
pub fn name() -> &'static str {
    if tauri::is_dev() { r"Local\IMWorkbench.show.dev" } else { r"Local\IMWorkbench.show" }
}

pub struct Instance(HANDLE);
// SAFETY: 事件句柄可以在任意线程上等待、关闭
unsafe impl Send for Instance {}

impl Drop for Instance {
    fn drop(&mut self) {
        // SAFETY: 句柄由 claim 建立，只在这里关一次
        let _ = unsafe { CloseHandle(self.0) };
    }
}

/// 登录的用户能等、能通知（0x100002 = SYNCHRONIZE + EVENT_MODIFY_STATE），不能做别的。
/// 不写的话，以管理员身份运行时建的事件，普通权限的程序打不开。名字只在本会话里有效。
pub const USERS: &str = "D:(A;;0x100002;;;AU)";
/// 系统和管理员可以做任何操作。
const ADMINS: &str = "(A;;GA;;;SY)(A;;GA;;;BA)";

/// 建或打开事件，只要“等待”和“通知”两项权限；第二个值表示原来就有。
pub fn event(name: &str, access: &str) -> windows::core::Result<(Instance, bool)> {
    let mut sd = PSECURITY_DESCRIPTOR::default();
    // SAFETY: 描述符由系统分配，用完在下面释放；名字和描述符在调用期间有效
    unsafe {
        ConvertStringSecurityDescriptorToSecurityDescriptorW(&HSTRING::from(access), SDDL_REVISION_1, &mut sd, None)?;
        let attrs = SECURITY_ATTRIBUTES {
            nLength: size_of::<SECURITY_ATTRIBUTES>() as u32,
            lpSecurityDescriptor: sd.0,
            bInheritHandle: false.into(),
        };
        let rights = (EVENT_MODIFY_STATE | SYNCHRONIZATION_SYNCHRONIZE).0;
        // 自动复位，一次通知只唤醒一次
        let handle = CreateEventExW(Some(&attrs), &HSTRING::from(name), CREATE_EVENT(0), rights);
        // 紧接着取，中间没有别的系统调用
        let exists = GetLastError() == ERROR_ALREADY_EXISTS;
        LocalFree(Some(HLOCAL(sd.0)));
        Ok((Instance(handle?), exists))
    }
}

/// 占住名字；已经有程序在运行时返回 None，notify 为 true 时让它显示主窗口。
pub fn claim(name: &str, notify: bool) -> Result<Option<Instance>, String> {
    let fail = |e: Error| format!("检查是否已经在运行失败：{e}");
    let (me, exists) = match event(name, &format!("{USERS}{ADMINS}")) {
        // 打不开说明名字已经被占了，只是没有权限通知它
        Err(e) if e.code() == ERROR_ACCESS_DENIED.to_hresult() => return Ok(None),
        r => r.map_err(fail)?,
    };
    if !exists {
        return Ok(Some(me));
    }
    if notify {
        // SAFETY: 句柄有效；刚被双击的程序有权把前台让给别的程序，否则那边的窗口只会在任务栏闪
        unsafe {
            let _ = AllowSetForegroundWindow(ASFW_ANY);
            SetEvent(me.0).map_err(fail)?;
        }
    }
    Ok(None)
}

impl Instance {
    /// 等一次通知；超时返回 false。
    pub fn wait(&self, ms: u32) -> bool {
        // SAFETY: 句柄有效
        unsafe { WaitForSingleObject(self.0, ms) == WAIT_OBJECT_0 }
    }

    /// 每次被通知时调用 show，直到程序退出。
    pub fn listen(self, show: impl Fn() + Send + 'static) {
        std::thread::spawn(move || {
            while self.wait(INFINITE) {
                show();
            }
        });
    }
}
