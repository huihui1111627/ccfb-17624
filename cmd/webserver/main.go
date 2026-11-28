// webserver 提供静态页面与仿真数据的本地 HTTP 服务。
// 用法：go run ./cmd/webserver，然后浏览器打开 http://localhost:8080
package main

import (
	"flag"
	"log"
	"net/http"
)

func main() {
	addr := flag.String("addr", ":8080", "监听地址")
	dir := flag.String("dir", "web", "静态资源目录")
	flag.Parse()

	fs := http.FileServer(http.Dir(*dir))
	http.Handle("/", fs)
	log.Printf("处理器电源仿真面板已启动: http://localhost%s （目录 %s）", *addr, *dir)
	log.Fatal(http.ListenAndServe(*addr, nil))
}
