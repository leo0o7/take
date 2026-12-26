# Step 4a: Office previews

Read docs/step2.md, docs/decisions.md and the preview code. Same safety, speed,
caching and testing rules as step 2.

- docx, xlsx, pptx, odt/ods/odp, pages/numbers/key, rtf: first page as an image
  from Quick Look, with a header line giving type and size.
- Ctrl-P toggles to extracted text where it can be had cheaply: textutil for
  doc, docx, odt, rtf; for xlsx and pptx read the ZIP's XML with the standard
  library, bounded in size and time. Otherwise stay on the image.
- Files are untrusted: no escape sequences reach the terminal, no network access
  (check what textutil and Quick Look do with remote references and report it),
  bounded memory and time. A failed thumbnail falls back to text, then details.
- Include these types in background preparation.

Visual polish (step 4b) waits for the user's feedback.
