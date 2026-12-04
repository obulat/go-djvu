package djvu_test

import (
	"fmt"
	"image/png"
	"log"
	"os"

	djvu "github.com/obulat/go-djvu"
)

// Render a book's first page 800 pixels wide, and list its words.
func Example() {
	doc, err := djvu.Open("book.djvu")
	if err != nil {
		log.Fatal(err)
	}
	defer doc.Close()

	info, err := doc.PageInfo(0)
	if err != nil {
		log.Fatal(err)
	}
	img, err := doc.Render(0, 800, 800*info.Height/info.Width)
	if err != nil {
		log.Fatal(err)
	}
	f, err := os.Create("page1.png")
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	png.Encode(f, img)

	words, _ := doc.Words(0)
	for _, w := range words {
		fmt.Println(w.Text, w.Box)
	}
}
