package file

import (
	"bufio"
	"errors"
	"io"
)

// segmentWriter 把明文按 1 MB 分段加密写进 w。第一段的序号是 first（上传的块从它在整个 blob 里的位置开始），
// last 是整个 blob 最后一段的序号，用来打末段标记。写满一段就加密写出，Close 写出不满一段的末尾。
type segmentWriter struct {
	w     io.Writer
	s     *sealer
	buf   []byte
	out   []byte
	index int64
	last  int64
	err   error
}

// errSegmentLength 是写进来的明文和段的位置对不上：超出了最后一段，或不是最后一段却不满 1 MB。
var errSegmentLength = errors.New("file: 明文长度和分段位置不符")

func newSegmentWriter(w io.Writer, s *sealer, first, last int64) *segmentWriter {
	return &segmentWriter{w: w, s: s, buf: make([]byte, 0, SegmentSize), index: first, last: last}
}

func (sw *segmentWriter) Write(p []byte) (int, error) {
	n := 0
	for len(p) > 0 && sw.err == nil {
		k := min(len(p), SegmentSize-len(sw.buf))
		sw.buf = append(sw.buf, p[:k]...)
		p, n = p[k:], n+k
		if len(sw.buf) == SegmentSize {
			sw.flush()
		}
	}
	return n, sw.err
}

func (sw *segmentWriter) flush() {
	if sw.index > sw.last || len(sw.buf) < SegmentSize && sw.index != sw.last {
		sw.err = errSegmentLength
		return
	}
	sw.out = sw.s.seal(sw.out[:0], sw.buf, sw.index, sw.index == sw.last)
	if _, err := sw.w.Write(sw.out); err != nil {
		sw.err = err
		return
	}
	sw.index++
	sw.buf = sw.buf[:0]
}

// Close 写出剩下不满一段的明文；不关闭 w。
func (sw *segmentWriter) Close() error {
	if sw.err == nil && len(sw.buf) > 0 {
		sw.flush()
	}
	return sw.err
}

// sealAll 把 r 的全部内容分段加密写进 w，返回明文字节数；没有内容时报错。
// 末段标记要在写这一段时就定下来，所以每段都先往后多看一个字节。
func sealAll(w io.Writer, s *sealer, r io.Reader) (int64, error) {
	br := bufio.NewReader(r)
	plain := make([]byte, SegmentSize)
	var out []byte
	var size int64
	for index := int64(0); ; index++ {
		var n int
		var err error
		for n < len(plain) && err == nil { // 不用 io.ReadFull：它分不清正常结束和 r 自己报的 ErrUnexpectedEOF（传到一半断开）
			var k int
			k, err = br.Read(plain[n:])
			n += k
		}
		if err == nil {
			_, err = br.Peek(1)
		}
		last := err == io.EOF //nolint:errorlint // 按 io.Reader 的约定，正常结束就是 io.EOF 本身
		if err != nil && !last {
			return 0, err
		}
		if n == 0 { // 只会出现在第一段：后面的段都先看过还有内容
			return 0, errors.New("file: 不能存空的 blob")
		}
		out = s.seal(out[:0], plain[:n], index, last)
		if _, err := w.Write(out); err != nil {
			return 0, err
		}
		size += int64(n)
		if last {
			return size, nil
		}
	}
}

// Reader 解密一个 blob，可以按区间读；可并发使用。
type Reader struct {
	f    io.ReaderAt
	s    *sealer
	size int64 // 明文字节数
	segs int64
}

func newReader(f io.ReaderAt, s *sealer, size int64) *Reader {
	return &Reader{f: f, s: s, size: size, segs: SegmentCount(size)}
}

// segment 解密第 i 段，明文写进 buf（容量至少 1 MB），返回明文。
func (r *Reader) segment(i int64, buf, plain []byte) ([]byte, error) {
	n := int64(SegmentSize)
	if i == r.segs-1 {
		n = r.size - i*SegmentSize
	}
	seg := buf[:n+SegmentOverhead]
	if _, err := r.f.ReadAt(seg, i*(SegmentSize+SegmentOverhead)); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, ErrCorrupt // 截断了
		}
		return nil, err
	}
	return r.s.open(plain[:0], seg, i, i == r.segs-1)
}

// Copy 把明文 [off, off+n) 解密写进 w，返回写出的字节数。区间要在文件范围内。
func (r *Reader) Copy(w io.Writer, off, n int64) (int64, error) {
	if off < 0 || n < 0 || off+n > r.size {
		return 0, errors.New("file: 读取区间超出文件范围")
	}
	buf := make([]byte, SegmentSize+SegmentOverhead)
	plain := make([]byte, 0, SegmentSize)
	var done int64
	for done < n {
		pos := off + done
		p, err := r.segment(pos/SegmentSize, buf, plain)
		if err != nil {
			return done, err
		}
		p = p[pos%SegmentSize:]
		p = p[:min(int64(len(p)), n-done)]
		k, err := w.Write(p)
		done += int64(k)
		if err != nil {
			return done, err
		}
	}
	return done, nil
}
