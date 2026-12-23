//! 「桌面端适配与兼容性」：主窗口的大小跟着屏幕和系统缩放走。

use im_desktop::plugins::fit::{adjust, center, plan, reachable, Now, Plan, Screen, Track};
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

/// 照着 tao 的顺序走一遍的假窗口：缩放变了先发事件，事件处理完才改大小。
struct Fake {
    now: Now,
    on: Screen,
    track: Track,
}

const HD: Rect = Rect { x: 0, y: 0, w: 1920, h: 1032 };

impl Fake {
    /// 在这块屏幕上刚建好，按配置的大小居中。
    fn new(on: Screen) -> Self {
        let inner = ((WANT.0 * on.scale) as u32, (WANT.1 * on.scale) as u32);
        let now = Now { outer: Rect { x: 0, y: 0, w: inner.0 + 16, h: inner.1 + 39 }, inner, maximized: false };
        let mut fake = Self { now, on, track: Track::default() };
        assert!(!fake.track.changed(on, true), "窗口正在建时由 setup 来算");
        fake.apply();
        fake
    }

    fn apply(&mut self) {
        let old_min = self.track.start();
        let (min, change) = adjust(self.now, self.on, WANT, MIN, old_min);
        if let Some(c) = change {
            let outer = Rect { x: c.at.0, y: c.at.1, w: c.size.0 + 16, h: c.size.1 + 39 };
            self.now = Now { outer, inner: c.size, maximized: c.maximize };
        }
        self.track.finish(self.on, min);
    }

    fn resize(&mut self, ratio: f64) {
        let px = |v: u32| (f64::from(v) * ratio) as u32;
        self.now.inner = (px(self.now.inner.0), px(self.now.inner.1));
        (self.now.outer.w, self.now.outer.h) = (self.now.inner.0 + 16, self.now.inner.1 + 39);
    }

    /// 返回 true 表示算过了；busy 时还要再等。
    fn settle(&mut self, busy: bool) -> bool {
        let go = self.track.settle(Some(self.on), busy) == Some(true);
        if go {
            self.apply();
        }
        go
    }

    fn fits(&self) -> bool {
        let (o, w) = (self.now.outer, self.on.work);
        self.now.maximized || (o.x >= w.x && o.y >= w.y && o.x + o.w as i32 <= w.x + w.w as i32 && o.y + o.h as i32 <= w.y + w.h as i32)
    }
}

#[test]
fn 改系统缩放时_等窗口改完大小再算() {
    let mut win = Fake::new(Screen { work: HD, scale: 1.0 });
    assert_eq!(win.now.inner, (1440, 900));
    win.on.scale = 1.5;
    // 这时大小还是旧的，按它算会以为放得下
    assert!(win.track.changed(win.on, true));
    win.resize(1.5);
    assert!(!win.track.changed(win.on, false), "已经在等了，不重复等");
    assert!(!win.fits());
    assert!(win.settle(false));
    assert!(win.fits() && win.now.maximized);
    assert!(!win.track.changed(win.on, false), "算过了，再移动不用算");
}

#[test]
fn 屏幕已经算过_显示时才改大小的也要再算() {
    // 藏在托盘里时改了缩放：显示之前按新屏幕算过，显示时 Windows 才放大窗口
    let mut win = Fake::new(Screen { work: Rect { w: 2560, h: 1392, ..HD }, scale: 1.0 });
    win.on.scale = 1.25;
    win.apply();
    assert!(win.track.changed(win.on, true));
    win.resize(1.6);
    assert!(win.settle(false) && win.fits());
}

#[test]
fn 拖到放不下的屏幕_松手后再算() {
    let mut win = Fake::new(Screen { work: Rect { w: 3840, h: 2088, ..HD }, scale: 1.5 });
    let small = Screen { work: Rect { x: 3840, y: 0, w: 1920, h: 1008 }, scale: 1.5 };
    win.on = small;
    win.now.outer.x = 3900;
    assert!(win.track.changed(small, false));
    let before = win.now.inner;
    assert!(!win.settle(true) && win.now.inner == before, "还拖着，不抢着改");
    assert!(!win.track.changed(small, false), "拖动中一直移动，只等一个");
    assert!(win.settle(false));
    assert!(win.fits());
}

#[test]
fn 放得下时不动用户调过的大小() {
    let mut win = Fake::new(Screen { work: Rect { w: 3840, h: 2088, ..HD }, scale: 1.0 });
    win.now.inner = (1600, 940);
    (win.now.outer.w, win.now.outer.h) = (1616, 979);
    let before = win.now.outer;
    win.on.work.h = 2040;
    assert!(win.track.changed(win.on, false) && win.settle(false));
    assert_eq!(win.now.outer, before);
}

#[test]
fn 调整时又变了缩放_再算一次() {
    let (big, small) = (Screen { work: HD, scale: 1.0 }, Screen { work: HD, scale: 1.5 });
    let mut track = Track::default();
    track.start();
    track.finish(big, MIN);
    assert!(track.changed(small, true));
    assert_eq!(track.settle(Some(small), false), Some(true));
    let min = track.start().unwrap();
    assert!(track.changed(small, true), "挪窗口时跨到了缩放不同的屏幕");
    track.finish(small, min);
    assert_eq!(track.settle(Some(small), false), Some(true));
}
