package main

/*
#include <jni.h>
#include <stdlib.h>
static JavaVM *vm;
static jclass activity;
static void setup(JNIEnv *env, jclass cls) {
 if (!activity) {
  (*env)->GetJavaVM(env,&vm);
  activity = (*env)->NewGlobalRef(env,cls);
 }
}
static int length(JNIEnv *env,jbyteArray bytes){return bytes ? (*env)->GetArrayLength(env,bytes) : 0;}
static void readBytes(JNIEnv *env,jbyteArray src, void *out,int n){(*env)->GetByteArrayRegion(env,src,0,n,out);}
static int requestActivity(void *name, int n, int operation){
 JNIEnv *env;
 int attach=(*vm)->GetEnv(vm,(void**)&env,JNI_VERSION_1_6)==JNI_EDETACHED;
 if(attach && (*vm)->AttachCurrentThread(vm,&env,NULL)!=JNI_OK)return 0;
 jbyteArray arg=(*env)->NewByteArray(env,n);
 if(n)(*env)->SetByteArrayRegion(env,arg,0,n,name);
 const char *action=operation==3 ? "sessions" : operation==2 ? "install" : operation==1 ? "browse" : "pick";
 jmethodID method=(*env)->GetStaticMethodID(env,activity,action,"([B)V");
 if(method)(*env)->CallStaticVoidMethod(env,activity,method,arg);
 int ok=!(*env)->ExceptionCheck(env);
 if(!ok)(*env)->ExceptionClear(env);
 (*env)->DeleteLocalRef(env,arg);
 if(attach)(*vm)->DetachCurrentThread(vm);
 return ok;
}
*/
import "C"
import (
	"sync"
	"unsafe"
)

var platform struct {
	sync.Mutex
	dir string
	key []byte
}

func byteArray(env *C.JNIEnv, b C.jbyteArray) []byte {
	n := int(C.length(env, b))
	out := make([]byte, n)
	if n > 0 {
		C.readBytes(env, b, unsafe.Pointer(&out[0]), C.int(n))
	}
	return out
}

//export Java_org_fego_SailActivity_configure
func Java_org_fego_SailActivity_configure(env *C.JNIEnv, cls C.jclass, dir, key C.jbyteArray) {
	C.setup(env, cls)
	platform.Lock()
	defer platform.Unlock()
	platform.dir = string(byteArray(env, dir))
	platform.key = byteArray(env, key)
}

func device() (string, []byte) {
	platform.Lock()
	defer platform.Unlock()
	return platform.dir, platform.key
}

//export Java_org_fego_SailActivity_chosen
func Java_org_fego_SailActivity_chosen(env *C.JNIEnv, cls C.jclass, fd C.jint, name C.jbyteArray) {
	chosen(int(fd), string(byteArray(env, name)))
}

func choose(name string) {
	if C.requestActivity(unsafe.Pointer(unsafe.StringData(name)), C.int(len(name)), 0) == 0 {
		chosen(-2, "")
	}
}

func browse(target string) bool {
	return C.requestActivity(unsafe.Pointer(unsafe.StringData(target)), C.int(len(target)), 1) != 0
}

func install(version string) bool {
	return C.requestActivity(unsafe.Pointer(unsafe.StringData(version)), C.int(len(version)), 2) != 0
}

func sessionService(active bool) {
	var enabled byte
	if active {
		enabled = 1
	}
	C.requestActivity(unsafe.Pointer(&enabled), 1, 3)
}
