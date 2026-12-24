#import <UIKit/UIKit.h>
#import <Security/Security.h>
#import <fcntl.h>
#import <unistd.h>
extern void sailPicked(int fd, const char *name);
extern void sailMemoryWarning(void);

void watchMemoryWarnings(void) {
    static dispatch_once_t once;
    dispatch_once(&once, ^{
        [NSNotificationCenter.defaultCenter addObserverForName:UIApplicationDidReceiveMemoryWarningNotification
            object:nil queue:nil usingBlock:^(NSNotification *note) { sailMemoryWarning(); }];
    });
}

int storageKey(void *data) {
 @autoreleasepool {
    NSMutableDictionary *q = [@{(__bridge id)kSecClass:(__bridge id)kSecClassGenericPassword,
          (__bridge id)kSecAttrService:@"io.github.zatxm.sshsail",(__bridge id)kSecAttrAccount:@"vault",
          (__bridge id)kSecReturnData:@YES} mutableCopy];
    CFTypeRef value=NULL;
    OSStatus status=SecItemCopyMatching((__bridge CFDictionaryRef)q,&value);
    if(status==errSecSuccess) {
        NSData *key=(__bridge NSData*)value;
        BOOL ok=key.length==32;
        if(ok) memcpy(data,key.bytes,32);
        CFRelease(value);
        return ok;
    }
    if(status!=errSecItemNotFound||SecRandomCopyBytes(kSecRandomDefault,32,data)) return 0;
    [q removeObjectForKey:(__bridge id)kSecReturnData];
    q[(__bridge id)kSecValueData]=[NSData dataWithBytes:data length:32];
    q[(__bridge id)kSecAttrAccessible]=(__bridge id)kSecAttrAccessibleWhenUnlockedThisDeviceOnly;
    return SecItemAdd((__bridge CFDictionaryRef)q,NULL)==errSecSuccess;
 }
}

@interface SailPicker : NSObject <UIDocumentPickerDelegate>
@end
@implementation SailPicker
-(void)documentPickerWasCancelled:(UIDocumentPickerViewController *)p {sailPicked(-1,"");}
-(void)documentPicker:(UIDocumentPickerViewController *)p didPickDocumentsAtURLs:(NSArray<NSURL *> *)urls {
 NSURL *url=urls.firstObject;
 if(!url){sailPicked(-1,"");return;}
 BOOL scoped=[url startAccessingSecurityScopedResource];
 int fd=open(url.fileSystemRepresentation,O_RDONLY);
 if(scoped) [url stopAccessingSecurityScopedResource];
 sailPicked(fd<0?-2:fd,url.lastPathComponent.UTF8String);
}
@end

void pickDocument(const char *name) {
 @autoreleasepool {
  if(name[0]){
    NSURL *dir=[NSFileManager.defaultManager URLsForDirectory:NSDocumentDirectory inDomains:NSUserDomainMask].firstObject;
    NSURL *file=[dir URLByAppendingPathComponent:[NSString stringWithUTF8String:name].lastPathComponent];
    int fd=open(file.fileSystemRepresentation,O_WRONLY|O_CREAT|O_EXCL,0600);
    sailPicked(fd<0?-2:fd,name);
    return;
  }
  dispatch_async(dispatch_get_main_queue(),^{
   static SailPicker *delegate;
   if(!delegate) delegate=[SailPicker new];
   UIViewController *vc=nil;
   for(UIScene *scene in UIApplication.sharedApplication.connectedScenes){
     if(scene.activationState!=UISceneActivationStateForegroundActive || ![scene isKindOfClass:UIWindowScene.class])continue;
     vc=((UIWindowScene*)scene).keyWindow.rootViewController;
     if(vc)break;
   }
   if(!vc||vc.presentedViewController){sailPicked(-2,"");return;}
   UIDocumentPickerViewController *p=[[UIDocumentPickerViewController alloc] initWithDocumentTypes:@[@"public.item"] inMode:UIDocumentPickerModeOpen];
   p.delegate=delegate;
   [vc presentViewController:p animated:YES completion:nil];
  });
 }
}

int browseURL(const char *target) {
 @autoreleasepool {
    NSURL *url=[NSURL URLWithString:[NSString stringWithUTF8String:target]];
    if(![url.scheme isEqualToString:@"https"]) return 0;
    dispatch_async(dispatch_get_main_queue(),^{
       [UIApplication.sharedApplication openURL:url options:@{} completionHandler:nil];
    });
    return 1;
 }
}
