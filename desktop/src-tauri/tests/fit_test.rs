//! 「桌面端适配与兼容性」：主窗口的大小跟着屏幕和系统缩放走。

use im_desktop::plugins::fit::{center, plan, reachable, Plan};
use im_desktop::plugins::popup::Rect;

const WANT: (f64, f64) = (1440.0, 900.0);
const MIN: (f64, f64) = (1280.0, 720.0);

/// 屏幕（物理像素）按缩放比例去掉任务栏（逻辑 48），标题栏和边框占逻辑 16 × 39。
fn on(screen: (u32, u32), scale: f64) -> Plan {
    let px = |v: f64| (v * scale).round() as u32;
    plan((screen.0, screen.1 - px(48.0)), (px(16.0), px(39.0)), scale, WANT, MIN)
}

#[test]
fn full_hd_at_100_keeps_the_configured_size() {
    let p = on((1920, 1080), 1.0);
    assert_eq!(p, Plan { min: MIN, size: WANT, maximize: false });
}

#[test]
fn full_hd_at_125_shrinks_the_height_to_the_work_area() {
    // 逻辑 1536 × 864，去掉任务栏、标题栏剩 1520 × 777
    let p = on((1920, 1080), 1.25);
    assert_eq!(p.min, MIN);
    assert_eq!(p.size, (1440.0, 776.0));
    assert!(!p.maximize);
}

#[test]
fn full_hd_at_150_and_200_is_smaller_than_the_minimum_so_it_maximizes() {
    let p = on((1920, 1080), 1.5);
    assert!(p.maximize);
    assert_eq!(p.min, (1264.0, 632.0));
    assert_eq!(p.size, p.min, "还原后也不伸到屏幕外面");

    let p = on((1920, 1080), 2.0);
    assert!(p.maximize);
    assert_eq!(p.min, (944.0, 453.0));
}

#[test]
fn larger_screens_keep_the_configured_size_at_every_scale() {
    for (screen, scale) in [((2560, 1440), 1.0), ((2560, 1440), 1.25), ((3840, 2160), 1.5), ((3840, 2160), 2.0)] {
        let p = on(screen, scale);
        assert_eq!(p, Plan { min: MIN, size: WANT, maximize: false }, "{screen:?} {scale}");
    }
    // 2560 × 1440 缩放 150%：逻辑 960 高，去掉任务栏和标题栏放不下 900
    assert_eq!(on((2560, 1440), 1.5), Plan { min: MIN, size: (1440.0, 872.0), maximize: false });
    // 缩放 200%：逻辑只有 1280 × 720
    assert!(on((2560, 1440), 2.0).maximize);
}

#[test]
fn a_size_the_user_picked_stays_when_it_fits() {
    let p = plan((3840, 2064), (32, 78), 2.0, (1600.0, 940.0), MIN);
    assert_eq!(p.size, (1600.0, 940.0));
}

#[test]
fn a_window_is_lost_when_its_title_bar_is_off_the_screen() {
    let work = Rect { x: 0, y: 0, w: 1920, h: 1032 };
    let at = |x, y| Rect { x, y, w: 1440, h: 900 };
    assert!(reachable(at(240, 60), work, 32));
    assert!(reachable(at(-1000, 60), work, 32), "左边还露出一截标题栏");
    assert!(reachable(at(-7, -7), work, 32), "贴边时外框会伸出去几个像素");
    assert!(!reachable(at(-1420, 60), work, 32));
    assert!(!reachable(at(240, 1010), work, 32), "标题栏在任务栏后面");
    assert!(!reachable(at(2100, 60), work, 32), "所在的显示器拔掉了");
    assert!(!reachable(at(240, -200), work, 32));
}

#[test]
fn centers_inside_the_work_area_of_its_own_monitor() {
    let left = Rect { x: -1920, y: 0, w: 1920, h: 1032 };
    assert_eq!(center((1456, 939), left), (-1920 + 232, 46));
    assert_eq!(center((4000, 2000), left), (-1920, 0));
}
