export function trimContent(value: string) {
  const space = /\p{White_Space}/u
  let start = 0
  let end = value.length
  while (start < end && space.test(value.charAt(start))) start++
  while (start < end && space.test(value.charAt(end - 1))) end--
  return value.slice(start, end)
}
