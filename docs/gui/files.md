# File browser

Right-click a running instance in Explorer or Dashboard and choose **File
browser**. You can also click **Files** in Inspector, use the **+** on a tab
bar, or search for **File browser** in the command palette.

The panel follows the active instance, even in a separate window. It starts
at the workspace inside that instance. The home button returns there. Click
a folder in the path bar to go up, or press `Ctrl+L` (`⌘L` on macOS) to enter
a path. Use `/` to filter the current folder and `F5` to refresh it.

![The file browser follows the atlas instance, with a grid of folders, photos, source files, a PDF, a font, audio and video](files.png)

## Browse from the sidebar

Use **+** beside **Explorer** and choose **File browser**, or drag the file
browser tab into that tab bar. You can close Explorer and keep **Files** in
its place. The compact panel starts in list view. Use the grid and list
buttons to choose a view independently for narrow and wide panels.

Press Space, press Enter, or double-click a file to preview it in a tab in
the main area. Click another file to update that tab. Use the left and
right arrow keys in the preview to step through files. Esc closes the
preview and returns focus to Files.

![Files beside the Explorer tab with a selected image open in the main area](files-sidebar.png)

The **…** in a long path opens earlier folders. The **…** beside the
filter keeps commands such as upload, download and new folder available
as the panel gets narrower.

![A narrow thumbnail grid in place of Explorer, with a map open in the main area](files-sidebar-grid.png)

[See the browser at its minimum width with a PDF open](files-sidebar-min.png)

## Copy files and folders

Select items with `Ctrl` (`⌘` on macOS) or a range with `Shift`. Switch to
list view to compare sizes and modification times.

- **Within the instance**, drag a selection onto a folder or a breadcrumb.
  You can also copy, open the destination and paste, or right-click it and
  choose **Paste into folder**. Copies keep both items when names collide.
- **From your computer**, drag files in from your file manager or copy them
  there and paste in the panel. **Upload** opens a file picker. The **…**
  menu also offers **Upload folders**.
- **From the clipboard**, copy a screenshot or use **Copy image** in a
  browser. Press `Ctrl+V` (`⌘V` on macOS) to save it in the current folder,
  or right-click a folder and choose **Paste into folder**. A screenshot
  becomes `image.png`, then `image copy.png` if the first name is taken.
  Copied files keep their original names and formats.
  [See a pasted image selected in Files and open in the main pane](files-paste.png).
- **To your computer**, select files in Fleet and press `Ctrl+C` (`⌘C` on
  macOS). When Fleet confirms the copy, open the destination in your file
  manager and paste. On Wayland, if you switch apps before the files are
  ready, return to Fleet and choose **Copy** to finish without downloading
  again. You can also drag the selection directly into the destination
  folder. For a slow transfer, keep holding the mouse button. Once the
  files are ready, move the pointer over the destination until you see the
  copy cursor. GNOME Files may need a little movement even if you're already
  over the folder. If you release early, drag the same selection again.
  Fleet reuses the download in progress or the files it just prepared.
  **Download** lets you choose a destination folder directly.

Use `Ctrl+C` and `Ctrl+V` (`⌘C` and `⌘V` on macOS) for files. **Copy path**
copies just the path as text. For desktop pastes and drags, Fleet prepares
a private temporary copy on your computer and removes it when the app quits.
A paste back into the same instance can use the original immediately.
Folder transfers between the desktop and Codespaces, and folder uploads to
Coder, have the same limits as `fleet copy`. Transfer individual files there.

![Two selected photos and the file actions menu in list view](files-list.png)

## Preview a file

In a wide panel, Space or a double-click opens a preview in place. Use the
left and right arrows to step through files and Esc to return to the folder.

Fleet loads thumbnails for visible items. They include images, video stills,
audio waveforms, PDF first pages, font samples, text and code, ZIP contents,
and embedded previews or text from Office and OpenDocument files. Some media
formats and large video stills benefit from FFmpeg in the instance. Support
depends on the available codecs. Unsupported files keep their type icons.

Text previews show up to 256 KiB. Full media and document previews are
limited to 16 MiB. Use **Download** for the complete file.

![The first page of a PDF inside the file browser with previous, next and download controls](files-preview.png)
