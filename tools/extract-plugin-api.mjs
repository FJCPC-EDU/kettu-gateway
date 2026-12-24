// Extracts the @kettuai/plugin-api files that Kettu embeds in its template chunk (app.asar)
// into <outDir>, byte for byte as the chunk holds them.
//
//   node tools/extract-plugin-api.mjs <path/to/app.asar> <outDir>
//
// Kettu's app.asar packs one file, out/main/chunks/template-<hash>.cjs, in which every file of
// the npm package is a top-level JavaScript string literal:
//
//   // packages/plugin-api/index.d.ts?raw
//   var index_d_default = "…";
//
// and apiFilesOf() at its end lists `${API}/<path in the package>` → <variable> for each. The
// chunk is read as text and never executed.
import fs from 'node:fs'
import path from 'node:path'

const [asarPath, outDir] = process.argv.slice(2)
if (!asarPath || !outDir) {
  console.error('usage: node extract-plugin-api.mjs <app.asar> <outDir>')
  process.exit(1)
}

const PREFIX = 'node_modules/@kettuai/plugin-api/'

// Reads a double-quoted JavaScript string literal that starts at text[start] and returns its
// value and the index after its closing quote.
function readString(text, start) {
  let value = ''
  let i = start + 1
  while (i < text.length) {
    const ch = text[i]
    if (ch === '"') return { value, end: i + 1 }
    if (ch !== '\\') {
      value += ch
      i += 1
      continue
    }
    const escape = text[i + 1]
    i += 2
    switch (escape) {
      case 'n': value += '\n'; break
      case 'r': value += '\r'; break
      case 't': value += '\t'; break
      case 'b': value += '\b'; break
      case 'f': value += '\f'; break
      case 'v': value += '\v'; break
      case 'x':
        value += String.fromCharCode(Number.parseInt(text.slice(i, i + 2), 16))
        i += 2
        break
      case 'u':
        if (text[i] === '{') {
          const close = text.indexOf('}', i)
          value += String.fromCodePoint(Number.parseInt(text.slice(i + 1, close), 16))
          i = close + 1
        } else {
          value += String.fromCharCode(Number.parseInt(text.slice(i, i + 4), 16))
          i += 4
        }
        break
      case '\n': break
      case '\r': if (text[i] === '\n') i += 1; break
      default: value += escape
    }
  }
  throw new Error('unterminated string literal')
}

// Returns the value of the top-level `var <name> = "…";` declaration.
function literalOf(text, name) {
  const at = text.search(new RegExp(`^var ${name.replace(/\$/g, '\\$')} = "`, 'm'))
  if (at === -1) throw new Error(`no string literal for ${name}`)
  const start = text.indexOf('"', at)
  const { value, end } = readString(text, start)
  if (text.slice(end, end + 2) !== ';\n' && text.slice(end, end + 1) !== ';') {
    throw new Error(`declaration of ${name} does not end where a string literal should`)
  }
  return value
}

const fd = fs.openSync(asarPath, 'r')
try {
  const head = Buffer.alloc(16)
  fs.readSync(fd, head, 0, 16, 0)
  const headerSize = head.readUInt32LE(12)
  const headerBuf = Buffer.alloc(headerSize)
  fs.readSync(fd, headerBuf, 0, headerSize, 16)
  const header = JSON.parse(headerBuf.toString('utf8'))
  // The header is padded to a multiple of 4 bytes; the files start after it.
  const base = 16 + headerSize + ((4 - (headerSize % 4)) % 4)

  const read = (entry) => {
    let node = header
    for (const part of entry.split('/')) {
      node = node.files?.[part]
      if (!node) throw new Error(`not in the archive: ${entry}`)
    }
    if (node.unpacked) throw new Error(`not packed in the archive: ${entry}`)
    const buf = Buffer.alloc(node.size)
    fs.readSync(fd, buf, 0, node.size, base + Number(node.offset))
    return buf
  }

  const chunks = header.files?.out?.files?.main?.files?.chunks?.files ?? {}
  const chunkPath = Object.keys(chunks)
    .filter((name) => /^template-[0-9a-f]+\.cjs$/.test(name))
    .map((name) => `out/main/chunks/${name}`)
    .find((entry) => read(entry).includes(PREFIX))
  if (!chunkPath) throw new Error('no out/main/chunks/template-*.cjs holds the plugin API')

  const text = read(chunkPath).toString('utf8')
  const table = text.slice(text.indexOf('function apiFilesOf()'))
  const listed = [...table.matchAll(/path: `\$\{API\}\/([^`]+)`,\s*text: ([A-Za-z_$][\w$]*)/g)]
  if (listed.length === 0) throw new Error('apiFilesOf() lists no file')

  const written = []
  for (const [, rel, name] of listed) {
    if (rel === '' || rel.includes('..') || path.isAbsolute(rel)) throw new Error(`unsafe path: ${rel}`)
    const content = literalOf(text, name)
    const dest = path.join(outDir, rel)
    fs.mkdirSync(path.dirname(dest), { recursive: true })
    fs.writeFileSync(dest, content, 'utf8')
    written.push(`${String(Buffer.byteLength(content, 'utf8')).padStart(7)}  ${rel}`)
  }
  console.log(`${chunkPath} -> ${outDir}\n${written.join('\n')}`)
} finally {
  fs.closeSync(fd)
}
