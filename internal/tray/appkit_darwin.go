//go:build !cgo

// AppKit fallback for cross-compiling without an Apple SDK.
package tray

import (
	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"sync/atomic"
	"unsafe"
)

type id = objc.ID

var sel = objc.RegisterName

func class(name string) id { return id(objc.GetClass(name)) }
func str(s string) id      { return class("NSString").Send(sel("stringWithUTF8String:"), s) }

var (
	app, menu, button, target id
	items                     = map[id]*MenuItem{}
	pending                   = make(chan func(), 128)
)

func Run(ready, exit func()) {
	if _, err := purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_GLOBAL|purego.RTLD_NOW); err != nil {
		panic(err)
	}
	pool := class("NSAutoreleasePool").Send(sel("new"))
	defer pool.Send(sel("drain"))
	app = class("NSApplication").Send(sel("sharedApplication"))
	app.Send(sel("setActivationPolicy:"), 1)
	delegate, err := objc.RegisterClass("cmproxyActions", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
		{Cmd: sel("clicked:"), Fn: func(_ id, _ objc.SEL, sender id) {
			if m := items[sender]; m != nil {
				select {
				case m.ClickedCh <- struct{}{}:
				default:
				}
			}
		}},
		{Cmd: sel("flush:"), Fn: func(_ id, _ objc.SEL, _ id) {
			for len(pending) > 0 {
				(<-pending)()
			}
		}},
	})
	if err != nil {
		panic(err)
	}
	target = id(delegate).Send(sel("new"))
	bar := class("NSStatusBar").Send(sel("systemStatusBar"))
	item := bar.Send(sel("statusItemWithLength:"), float64(-2))
	item.Send(sel("retain"))
	button = item.Send(sel("button"))
	menu = class("NSMenu").Send(sel("new"))
	menu.Send(sel("setAutoenablesItems:"), false)
	item.Send(sel("setMenu:"), menu)
	class("NSTimer").Send(sel("scheduledTimerWithTimeInterval:target:selector:userInfo:repeats:"), 0.15, target, sel("flush:"), id(0), true)
	ready()
	app.Send(sel("run"))
	exit()
}
func Quit()               { pending <- func() { app.Send(sel("stop:"), id(0)) } }
func SetTooltip(s string) { pending <- func() { button.Send(sel("setToolTip:"), str(s)) } }
func SetIcon(b []byte) {
	pending <- func() {
		data := class("NSData").Send(sel("dataWithBytes:length:"), unsafe.Pointer(&b[0]), len(b))
		image := class("NSImage").Send(sel("alloc")).Send(sel("initWithData:"), data)
		image.Send(sel("setSize:"), struct{ W, H float64 }{18, 18})
		button.Send(sel("setImage:"), image)
		image.Send(sel("release"))
	}
}

// macOS opens the menu on click.
func SetOnTapped(func()) {}

type MenuItem struct {
	obj       id
	ClickedCh chan struct{}
	checked   atomic.Bool
}

func AddSeparator()                           { menu.Send(sel("addItem:"), class("NSMenuItem").Send(sel("separatorItem"))) }
func AddMenuItem(title, tip string) *MenuItem { return AddMenuItemCheckbox(title, tip, false) }
func AddMenuItemCheckbox(title, tip string, on bool) *MenuItem {
	obj := menu.Send(sel("addItemWithTitle:action:keyEquivalent:"), str(title), sel("clicked:"), str(""))
	obj.Send(sel("setTarget:"), target)
	obj.Send(sel("setToolTip:"), str(tip))
	m := &MenuItem{obj: obj, ClickedCh: make(chan struct{}, 1)}
	items[obj] = m
	if on {
		m.Check()
	}
	return m
}
func (m *MenuItem) Disable()      { m.obj.Send(sel("setEnabled:"), false) }
func (m *MenuItem) Checked() bool { return m.checked.Load() }
func (m *MenuItem) Check() {
	m.checked.Store(true)
	pending <- func() { m.obj.Send(sel("setState:"), 1) }
}
func (m *MenuItem) Uncheck() {
	m.checked.Store(false)
	pending <- func() { m.obj.Send(sel("setState:"), 0) }
}
func (m *MenuItem) SetTitle(s string) { pending <- func() { m.obj.Send(sel("setTitle:"), str(s)) } }
