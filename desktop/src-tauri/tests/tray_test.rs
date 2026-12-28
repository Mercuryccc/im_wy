//! 「托盘常驻、通知与开机自启」：托盘图标的状态点、托盘菜单和提醒小窗口的定位。

use im_desktop::plugins::popup::{grow, place, Rect};
use im_desktop::plugins::tray::{draw_status, Tone};

fn opaque(w: u32, h: u32) -> Vec<u8> {
    (0..w * h).flat_map(|_| [0x1F, 0x56, 0xD8, 0xFF]).collect()
}

fn px(rgba: &[u8], w: u32, x: u32, y: u32) -> [u8; 4] {
    let i = ((y * w + x) * 4) as usize;
    [rgba[i], rgba[i + 1], rgba[i + 2], rgba[i + 3]]
}

#[test]
fn status_dot_is_drawn_in_the_corner_with_a_transparent_ring() {
    let (w, h) = (64, 64);
    let mut img = opaque(w, h);
    draw_status(&mut img, w, h, Tone::Online);
    // 左上角不动
    assert_eq!(px(&img, w, 2, 2), [0x1F, 0x56, 0xD8, 0xFF]);
    // 点的中心（右下角往里约 0.26 个边长）是绿色
    let c = (64.0 - 64.0 * 0.26) as u32;
    assert_eq!(px(&img, w, c, c), [0x3E, 0x8E, 0x5B, 0xFF]);
    // 点外面一圈是透明的（图标在暗色、亮色任务栏上都看得清点）
    let ring = c - (64.0 * 0.24 + 64.0 * 0.04) as u32;
    assert_eq!(px(&img, w, ring, c)[3], 0);

    let mut none = opaque(w, h);
    draw_status(&mut none, w, h, Tone::None);
    assert_eq!(none, opaque(w, h), "没登录时不加点");
}

#[test]
fn dnd_dot_has_a_moon_and_offline_is_grey() {
    let (w, h) = (64, 64);
    let mut dnd = opaque(w, h);
    draw_status(&mut dnd, w, h, Tone::Dnd);
    let mut off = opaque(w, h);
    draw_status(&mut off, w, h, Tone::Offline);
    let c = (64.0 - 64.0 * 0.26) as u32;
    assert_eq!(px(&off, w, c, c), [0x8A, 0x85, 0x7B, 0xFF]);
    // 免打扰：点里有深色的月牙，也有浅色的底
    let r = (64.0 * 0.24) as u32;
    let dot: Vec<_> = (c - r / 2..c + r / 2).flat_map(|y| (c - r / 2..c + r / 2).map(move |x| (x, y))).collect();
    assert!(dot.iter().any(|&(x, y)| px(&dnd, w, x, y) == [0x5E, 0x5A, 0x52, 0xFF]));
    assert!(dot.iter().any(|&(x, y)| px(&dnd, w, x, y) == [0xEF, 0xEB, 0xE3, 0xFF]));
}

#[test]
fn popup_is_placed_inside_the_work_area() {
    let work = Rect { x: 0, y: 0, w: 1920, h: 1032 };
    // 托盘在右下角：菜单的右下角对着鼠标，不越过工作区
    assert_eq!(place((1700, 1060), (300, 320), work), (1400, 712));
    // 鼠标太靠左上时整个挪进工作区
    assert_eq!(place((100, 100), (300, 320), work), (0, 0));
    // 第二块显示器在左边（坐标为负）
    let left = Rect { x: -1280, y: 0, w: 1280, h: 984 };
    assert_eq!(place((-10, 2000), (380, 200), left), (-390, 784));
    // 投影边：四边各向外扩
    assert_eq!(grow(work, 4), Rect { x: -4, y: -4, w: 1928, h: 1040 });
    assert_eq!(grow(work, -4), Rect { x: 4, y: 4, w: 1912, h: 1024 });
}

/// Windows 按系统缩放从程序图标里挑尺寸：托盘和标题栏 16–32，任务栏 32–64，资源管理器大图标到 256。
/// 缺了就拿别的尺寸缩放，会发虚。
#[test]
fn app_icon_has_every_size_windows_asks_for() {
    let ico = include_bytes!("../icons/icon.ico");
    let count = u16::from_le_bytes([ico[4], ico[5]]) as usize;
    let sizes: Vec<(u8, u8)> = (0..count).map(|i| (ico[6 + 16 * i], ico[7 + 16 * i])).collect();
    // 目录里 0 表示 256
    assert_eq!(sizes, [16, 20, 24, 32, 40, 48, 64, 0].map(|n| (n, n)));
}
