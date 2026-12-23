-- Pandoc Lua filter for converting mdoc(7) manual pages to GitHub-Flavored
-- Markdown (GFM).
--
-- Usage:
--   pandoc --from=mdoc --to=gfm-raw_html --lua-filter=doc/mdoc-gfm.lua \
--     doc/gamgee.1 -o doc/gamgee.1.md

local headings = {}

-- Compute a GitHub-style heading anchor slug.
local function gfm_slug(text)
  local s = text:lower():match("^%s*(.-)%s*$")
  s = s:gsub("[^%w%s_%-]", "")
  s = s:gsub(" ", "-")
  return s
end

-- Record every heading's anchor slug so Sx references link to real sections.
local function collect_headings(doc)
  local counts = {}
  for _, blk in ipairs(doc.blocks) do
    if blk.t == "Header" then
      local title = pandoc.utils.stringify(blk)
      local base = gfm_slug(title)
      local slug = base
      if counts[base] then
        slug = base .. "-" .. counts[base]
        counts[base] = counts[base] + 1
      else
        counts[base] = 1
      end
      headings[title] = slug
    end
  end
  return doc
end

-- Style mdoc spans cleanly without raw HTML, italicize .Ar arguments, and fix
-- pandoc's mdoc reader placing trailing .Pq punctuation inside ')'.
local function transform_inline(el)
  if el.t == "Span" then
    if el.classes:includes("Pa") or el.classes:includes("Xr") then
      return pandoc.Code(pandoc.utils.stringify(el))
    elseif el.classes:includes("Sx") then
      local title = pandoc.utils.stringify(el)
      local slug = headings[title]
      if slug then
        return pandoc.Link(el.content, "#" .. slug)
      end
      return pandoc.Emph(el.content)
    end
  elseif el.t == "Code" and el.classes:includes("variable") then
    return pandoc.Emph({ pandoc.Str(el.text) })
  elseif el.t == "Str" then
    local fixed = el.text:gsub("([.,;:])%)$", ")%1")
    if fixed ~= el.text then
      return pandoc.Str(fixed)
    end
  end
end

-- Merge adjacent Code or Emph inlines produced by .Ns so pandoc's GFM writer
-- does not emit broken `a``b` or *a**b* sequences.
local function merge_adjacent(inlines)
  local out = pandoc.List()
  for _, el in ipairs(inlines) do
    if el.t == "Code" and #out > 0 and out[#out].t == "Code" then
      out[#out] = pandoc.Code(out[#out].text .. el.text)
    elseif el.t == "Emph" and #out > 0 and out[#out].t == "Emph" then
      out[#out].content:extend(el.content)
    else
      out:insert(el)
    end
  end
  return out
end

return {
  { Pandoc = collect_headings },
  { Inline = transform_inline },
  { Inlines = merge_adjacent },
}
