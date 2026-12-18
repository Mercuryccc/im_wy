//! 桌面端壳：加载 web/apps/client 的 Vue 界面，Rust 只做浏览器做不到的系统能力。
//!
//! 骨架：窗口 + 加载 devUrl（apps/client 的 Vite dev server），
//! store、p2p、capture、tray、updater 五个插件空壳见 plugins/；
//! 各插件的实际功能按「验证：Tauri 桌面能力」（原型）→ im-desktop-store / bg-desktop-tray / offline-desktop-p2p / ops-installer（实现）推进。

mod plugins;

pub fn run() {
    tauri::Builder::default()
        .run(tauri::generate_context!())
        .expect("桌面端启动失败");
}
