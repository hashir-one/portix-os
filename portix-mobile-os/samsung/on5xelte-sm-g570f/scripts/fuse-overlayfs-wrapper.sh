#!/bin/sh
# Work around single-threaded fuse-overlayfs 1.13 self-deadlock on Linux 3.18.
# In single-threaded mode, fuse_lowlevel_notify_inval_inode blocks inside
# fuse_dev_do_write -> kern_path -> fuse_lookup_name on the same FUSE queue.
# Injecting threaded=1 ensures concurrent worker threads service lookups.
has_o=0
expect_o=0
for arg in "$@"; do
  shift
  if [ "$expect_o" -eq 1 ]; then
    expect_o=0
    has_o=1
    case ",$arg," in
      *,threaded=*|*,threaded,*) set -- "$@" "$arg" ;;
      *) set -- "$@" "$arg,threaded=1" ;;
    esac
    continue
  fi
  case "$arg" in
    -o)
      expect_o=1
      set -- "$@" "$arg"
      ;;
    -o*)
      has_o=1
      opts="${arg#-o}"
      case ",$opts," in
        *,threaded=*|*,threaded,*) set -- "$@" "$arg" ;;
        *) set -- "$@" "-o$opts,threaded=1" ;;
      esac
      ;;
    *)
      set -- "$@" "$arg"
      ;;
  esac
done
if [ "$has_o" -eq 0 ]; then
  set -- -o threaded=1 "$@"
fi
exec /usr/bin/fuse-overlayfs "$@"
