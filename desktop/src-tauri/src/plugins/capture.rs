//! 截图原型：一次 GDI 抓取整个虚拟屏幕，再按显示器裁切。
//!
//! 验证项（「验证：Tauri 桌面能力」）：两块缩放比例不同的显示器上截图坐标正确。
//! 进程按 PER_MONITOR_AWARE_V2 运行时，显示器矩形和抓到的像素都是
//! 物理像素，坐标按虚拟屏幕原点计算，不做任何缩放。
//! 框选和标注遮罩由前端在置顶全屏窗口里完成（file-desktop-capture），这里只供像素。

use base64::Engine as _;
use serde::Serialize;

#[derive(Debug, Serialize)]
pub struct MonitorShot {
    /// 显示器序号（枚举顺序，前端用它对应遮罩窗口）
    pub index: usize,
    /// 虚拟屏幕坐标（物理像素，可能为负——左侧显示器）
    pub x: i32,
    pub y: i32,
    pub width: i32,
    pub height: i32,
    /// 有效 DPI（96 = 100%）
    pub dpi: u32,
    /// dpi / 96
    pub scale: f64,
    /// PNG，base64
    pub png_base64: String,
}

#[tauri::command]
pub fn capture_all_monitors() -> Result<Vec<MonitorShot>, String> {
    capture_all()
}

#[cfg(windows)]
pub fn capture_all() -> Result<Vec<MonitorShot>, String> {
    use windows::Win32::Foundation::{BOOL, HWND, LPARAM, RECT};
    use windows::Win32::Graphics::Gdi::{
        BitBlt, CreateCompatibleBitmap, CreateCompatibleDC, DeleteDC, DeleteObject, EnumDisplayMonitors,
        GetDC, GetDIBits, GetMonitorInfoW, ReleaseDC, SelectObject, BITMAPINFO, BITMAPINFOHEADER,
        DIB_RGB_COLORS, HDC, HMONITOR, MONITORINFO, SRCCOPY,
    };
    use windows::Win32::UI::HiDpi::{
        GetDpiForMonitor, SetProcessDpiAwarenessContext,
        DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2, MDT_EFFECTIVE_DPI,
    };
    use windows::Win32::UI::WindowsAndMessaging::{
        GetSystemMetrics, SM_CXVIRTUALSCREEN, SM_CYVIRTUALSCREEN, SM_XVIRTUALSCREEN,
        SM_YVIRTUALSCREEN,
    };

    // 兜底声明（tao 建窗口时已设置过，重复设置返回 false，无害）
    unsafe {
        let _ = SetProcessDpiAwarenessContext(DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2);
    }

    // 1. 枚举显示器，记录物理矩形和 DPI
    struct Mon {
        left: i32,
        top: i32,
        right: i32,
        bottom: i32,
        dpi: u32,
    }
    let mut monitors: Vec<Mon> = Vec::new();
    unsafe extern "system" fn enum_cb(
        hmon: HMONITOR,
        _hdc: HDC,
        _rect: *mut RECT,
        lparam: LPARAM,
    ) -> BOOL {
        let list = unsafe { &mut *(lparam.0 as *mut Vec<Mon>) };
        let mut info = MONITORINFO {
            cbSize: std::mem::size_of::<MONITORINFO>() as u32,
            ..Default::default()
        };
        if unsafe { GetMonitorInfoW(hmon, &mut info) }.as_bool() {
            let mut dx = 0u32;
            let mut dy = 0u32;
            unsafe {
                let _ = GetDpiForMonitor(hmon, MDT_EFFECTIVE_DPI, &mut dx, &mut dy);
            }
            list.push(Mon {
                left: info.rcMonitor.left,
                top: info.rcMonitor.top,
                right: info.rcMonitor.right,
                bottom: info.rcMonitor.bottom,
                dpi: dx,
            });
        }
        true.into()
    }
    let enum_ok = unsafe {
        EnumDisplayMonitors(
            HDC(std::ptr::null_mut()),
            None,
            Some(enum_cb),
            LPARAM(&mut monitors as *mut _ as isize),
        )
    }
    .as_bool();
    if !enum_ok {
        return Err("枚举显示器失败".into());
    }
    if monitors.is_empty() {
        return Err("没有找到显示器".into());
    }

    // 2. 抓整个虚拟屏幕（物理像素）
    let (vx, vy, vw, vh) = unsafe {
        (
            GetSystemMetrics(SM_XVIRTUALSCREEN),
            GetSystemMetrics(SM_YVIRTUALSCREEN),
            GetSystemMetrics(SM_CXVIRTUALSCREEN),
            GetSystemMetrics(SM_CYVIRTUALSCREEN),
        )
    };
    if vw <= 0 || vh <= 0 {
        return Err("虚拟屏幕尺寸异常".into());
    }
    let cleanup = |screen_dc: HDC, mem_dc: HDC, bmp: windows::Win32::Graphics::Gdi::HBITMAP, old: windows::Win32::Graphics::Gdi::HGDIOBJ| unsafe {
        SelectObject(mem_dc, old);
        let _ = DeleteObject(windows::Win32::Graphics::Gdi::HGDIOBJ(bmp.0));
        let _ = DeleteDC(mem_dc);
        let _ = ReleaseDC(HWND(std::ptr::null_mut()), screen_dc);
    };
    let screen_dc = unsafe { GetDC(HWND(std::ptr::null_mut())) };
    let mem_dc = unsafe { CreateCompatibleDC(screen_dc) };
    let bmp = unsafe { CreateCompatibleBitmap(screen_dc, vw, vh) };
    let old = unsafe { SelectObject(mem_dc, windows::Win32::Graphics::Gdi::HGDIOBJ(bmp.0)) };
    if let Err(e) = unsafe { BitBlt(mem_dc, 0, 0, vw, vh, screen_dc, vx, vy, SRCCOPY) } {
        cleanup(screen_dc, mem_dc, bmp, old);
        return Err(format!("抓屏失败: {e}"));
    }

    // 3. 取像素（BGRA，顶行在前）
    let mut bi = BITMAPINFO {
        bmiHeader: BITMAPINFOHEADER {
            biSize: std::mem::size_of::<BITMAPINFOHEADER>() as u32,
            biWidth: vw,
            biHeight: -vh, // 负值 = 顶行在前
            biPlanes: 1,
            biBitCount: 32,
            biCompression: 0, // BI_RGB
            biSizeImage: 0,
            ..Default::default()
        },
        ..Default::default()
    };
    let mut pixels = vec![0u8; (vw * vh * 4) as usize];
    let got = unsafe {
        GetDIBits(
            mem_dc,
            bmp,
            0,
            vh as u32,
            Some(pixels.as_mut_ptr() as _),
            &mut bi,
            DIB_RGB_COLORS,
        )
    };
    cleanup(screen_dc, mem_dc, bmp, old);
    if got == 0 {
        return Err("读取屏幕像素失败".into());
    }

    // 4. 按显示器裁切并编码 PNG
    let mut shots = Vec::with_capacity(monitors.len());
    for (i, m) in monitors.iter().enumerate() {
        let (mx, my, mw, mh) = (m.left - vx, m.top - vy, m.right - m.left, m.bottom - m.top);
        if mw <= 0 || mh <= 0 {
            continue;
        }
        let mut rgba = vec![0u8; (mw * mh * 4) as usize];
        let vw4 = (vw * 4) as usize;
        let src_base = (my * vw + mx) as isize * 4;
        for row in 0..mh as usize {
            let src = src_base + (row * vw4) as isize;
            let dst = row * (mw as usize) * 4;
            let w4 = mw as usize * 4;
            if src < 0 || (src as usize) + w4 > pixels.len() {
                continue;
            }
            for px in 0..w4 {
                // BGRA -> RGBA
                rgba[dst + px] = match px % 4 {
                    0 => pixels[src as usize + px + 2],
                    1 => pixels[src as usize + px + 1],
                    2 => pixels[src as usize + px],
                    _ => 255,
                };
            }
        }
        let img = image::RgbaImage::from_raw(mw as u32, mh as u32, rgba)
            .ok_or("裁切后的像素数据不完整")?;
        let mut png = std::io::Cursor::new(Vec::new());
        img.write_to(&mut png, image::ImageFormat::Png)
            .map_err(|e| format!("PNG 编码失败: {e}"))?;
        let dpi = if m.dpi == 0 { 96 } else { m.dpi };
        shots.push(MonitorShot {
            index: i,
            x: m.left,
            y: m.top,
            width: mw,
            height: mh,
            dpi,
            scale: dpi as f64 / 96.0,
            png_base64: base64::engine::general_purpose::STANDARD.encode(png.into_inner()),
        });
    }
    Ok(shots)
}

#[cfg(not(windows))]
pub fn capture_all() -> Result<Vec<MonitorShot>, String> {
    Err("截图能力只在 Windows 上实现".into())
}
