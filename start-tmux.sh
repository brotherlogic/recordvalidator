#!/bin/bash

# Ensure the 'recordvalidator' session exists
if ! tmux has-session -t recordvalidator 2>/dev/null; then
  # Create a new session named 'recordvalidator', detached
  cd /workspaces/recordvalidator
  tmux new-session -d -s recordvalidator

  # Split the window horizontally (-h)
  # The left pane will remain a terminal
  # The right pane will run 'gh dash'
  tmux split-window -h -t recordvalidator "gh dash"
fi
