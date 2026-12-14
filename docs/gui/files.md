# File browser

Right-click a running instance in Explorer or Dashboard and choose **File
browser**. You can also click **Files** in Inspector, use the **+** on a tab
bar, or search for **File browser** in the command palette.

The panel follows the active instance, even in a separate window. It starts
at the workspace inside that instance. The home button returns there. Click
a folder in the path bar to go up, or press `Ctrl+L` (`⌘L` on macOS) to enter
a path. Use `/` to filter the current folder and `F5` to refresh it.

![The file browser follows the atlas instance, with a grid of folders, photos, source files, a PDF, a font, audio and video](files.png)

## Copy files and folders

Select items with `Ctrl` (`⌘` on macOS) or a range with `Shift`. Switch to
list view to compare sizes and modification times.

- **Within the instance**, drag a selection onto a folder or a breadcrumb.
  You can also copy, open the destination and paste, or right-click it and
  choose **Paste into folder**. Copies keep both items when names collide.
- **From your computer**, drag files in from your file manager or copy them
  there and paste in the panel. **Upload** opens a file picker. The **…**
  menu also offers **Upload folders**.
- **To your computer**, drag out to your file manager, or copy in Fleet
  and paste in the file manager. Wait for Fleet to prepare the files before
  dropping or pasting. If you release the mouse early, drag again when the
  files are ready. **Download** lets you choose a destination folder directly.

Use `Ctrl+C` and `Ctrl+V` (`⌘C` and `⌘V` on macOS) for files. **Copy path**
copies just the path as text. For desktop pastes and drags, Fleet prepares
a private temporary copy on your computer and removes it when the app quits.
A paste back into the same instance can use the original immediately.
Folder transfers between the desktop and Codespaces, and folder uploads to
Coder, have the same limits as `fleet copy`. Transfer individual files there.

![Two selected photos and the file actions menu in list view](files-list.png)

## Preview a file

Press Space or double-click to open a preview. Use the left and right arrows
to step through files and Esc to return to the folder.

Fleet loads thumbnails for visible items. They include images, video stills,
audio waveforms, PDF first pages, font samples, text and code, ZIP contents,
and embedded previews or text from Office and OpenDocument files. Some media
formats and large video stills benefit from FFmpeg in the instance. Support
depends on the available codecs. Unsupported files keep their type icons.

Text previews show up to 256 KiB. Full media and document previews are
limited to 16 MiB. Use **Download** for the complete file.

![The first page of a PDF inside the file browser with previous, next and download controls](files-preview.png)
