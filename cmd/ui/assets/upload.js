import { delivery } from './meetings.js'

const dialog = document.querySelector('#upload-dialog')
const file = dialog.querySelector('#file')
const drop = dialog.querySelector('#drop')
const send = dialog.querySelector('#send')
const error = dialog.querySelector('#upload-error')

let upload
let pending
let attempted = false

function reset() {
  attempted = false
  upload = null
  file.disabled = false
  send.disabled = true
  send.textContent = 'Загрузить'
  error.hidden = true
  dialog.querySelector('#filename').textContent = 'Выберите файл'
  dialog.querySelector('#filesize').textContent = 'или перетащите его сюда'
}

function select(files) {
  if (pending || !files.length) return
  const selected = files[0]
  reset()
  dialog.querySelector('#filename').textContent = selected.name
  dialog.querySelector('#filesize').textContent = selected.size.toLocaleString('ru') + ' байт · Выбрать другой'
  try {
    if (files.length !== 1) throw new Error('Выберите одну запись.')
    upload = delivery(selected)
    send.disabled = false
  } catch (err) {
    error.textContent = err.message
    error.hidden = false
  }
}

file.onchange = () => {
  select(file.files)
  file.value = ''
}
drop.ondragover = event => {
  event.preventDefault()
  drop.classList.add('dragging')
}
drop.ondragleave = () => drop.classList.remove('dragging')
drop.ondrop = event => {
  event.preventDefault()
  drop.classList.remove('dragging')
  select(event.dataTransfer.files)
}

dialog.querySelector('form').onsubmit = async event => {
  event.preventDefault()
  if (!upload || pending) return
  const controller = new AbortController()
  pending = controller
  attempted = true
  file.disabled = send.disabled = true
  send.textContent = 'Загрузка…'
  error.hidden = true
  try {
    const id = await upload(controller.signal)
    if (controller.signal.aborted) throw controller.signal.reason
    pending = null
    reset()
    dialog.close()
    location.assign('/?meeting=' + id)
  } catch (err) {
    error.textContent = controller.signal.aborted ? 'Загрузка прервана. Можно повторить отправку.' : err.message
    error.hidden = false
    send.textContent = 'Повторить отправку'
    pending = null
    file.disabled = send.disabled = false
  }
}

for (const button of document.querySelectorAll('.upload')) {
  button.onclick = () => dialog.showModal()
}
dialog.querySelector('#cancel-upload').onclick = () => dialog.close()
dialog.querySelector('#close-upload').onclick = () => dialog.close()
dialog.onclose = () => {
  pending?.abort()
  if (!attempted) reset()
}
