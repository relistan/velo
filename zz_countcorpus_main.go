package main
import (
 "fmt"
 "velo/internal/render/rendertest"
)
func main(){
 h,_:=rendertest.H5SC(); d,_:=rendertest.DOMPurify(); m,_:=rendertest.MailCases(); fmt.Println(len(h),len(d),len(m))
}
