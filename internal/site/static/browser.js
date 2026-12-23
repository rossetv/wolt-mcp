// Only a script can read these; each form that asks for them posts them with what was typed.
for (const form of document.forms) {
  const fill = (name, value) => {
    const field = form.elements.namedItem(name);
    if (field) field.value = value;
  };
  fill("screen_width", screen.width);
  fill("screen_height", screen.height);
  fill("colour_depth", screen.colorDepth);
  fill("tz_offset", new Date().getTimezoneOffset());
}
