Ask a vision model about an image you cannot see yourself. Use it whenever an image placeholder says the image is not visible to you, or when you need to inspect an image file.

The vision model sees only the image and your question: none of the conversation, files, or task. Put everything it needs into the question, and ask for exactly what you need (for example "Transcribe the error message in the dialog" or "Is the submit button aligned with the input field? Describe any misalignment"), not just "describe this".

`image` is either a reference copied from a placeholder (`att:<id>:<n>` for an attached image, `tool:<id>` for an image a tool returned) or a path to a PNG, JPEG, GIF or WebP file. Ask follow-up questions with further calls; each call is independent.
