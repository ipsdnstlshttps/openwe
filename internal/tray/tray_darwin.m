//go:build darwin && cgo

#import <AppKit/AppKit.h>

@interface OpenweTrayLauncher : NSObject
@property (strong) NSURL *script;
- (void)clicked:(id)sender;
@end

@implementation OpenweTrayLauncher
- (void)clicked:(id)sender {
    NSWorkspace *workspace = [NSWorkspace sharedWorkspace];
    NSURL *terminal = [workspace URLForApplicationWithBundleIdentifier:@"com.apple.Terminal"];
    if (terminal) {
        [workspace openURLs:@[self.script] withApplicationAtURL:terminal
            configuration:[NSWorkspaceOpenConfiguration configuration] completionHandler:nil];
    }
}
@end

void openweTray(const char *script, const char *pixels, int width, int height) {
    @autoreleasepool {
        NSApplication *app = [NSApplication sharedApplication];
        [app setActivationPolicy:NSApplicationActivationPolicyAccessory];

        OpenweTrayLauncher *launcher = [OpenweTrayLauncher new];
        launcher.script = [NSURL fileURLWithPath:[NSString stringWithUTF8String:script]];
        NSImage *image = [NSImage imageWithSize:NSMakeSize(width * 2, height * 2)
            flipped:YES drawingHandler:^BOOL(NSRect rect) {
                [NSColor.blackColor setFill];
                for (int y = 0; y < height; y++) {
                    for (int x = 0; x < width; x++) {
                        if (pixels[y * width + x] == '#') {
                            NSRectFill(NSMakeRect(x * 2, y * 2, 2, 2));
                        }
                    }
                }
                return YES;
            }];
        image.template = YES;
        NSStatusItem *item = [[NSStatusBar systemStatusBar] statusItemWithLength:NSVariableStatusItemLength];
        item.button.image = image;
        item.button.toolTip = @"Openwe";
        item.button.target = launcher;
        item.button.action = @selector(clicked:);
        [app run];
        [[NSStatusBar systemStatusBar] removeStatusItem:item];
        [launcher release];
    }
}
